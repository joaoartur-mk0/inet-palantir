package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// cycleOpts configura um ciclo de importação (palantir import e, na 0.5, o
// reconcile, que roda o mesmo ciclo).
type cycleOpts struct {
	mode      model.Mode
	devices   []string
	outDir    string // vazio: import.output_dir/<data-hora>
	startedAt time.Time
	trigger   string // o que disparou o ciclo (import_runs.trigger)
	// skipCSV: sem as planilhas em disco. O reconcile agendado roda a cada
	// poucos minutos; as linhas ficam no banco e o import report as refaz.
	skipCSV bool
	// waitLock: quanto esperar a trava com outro ciclo rodando (comandos
	// manuais); zero não espera (o job se adia).
	waitLock time.Duration
	// dedupe: gatilhos cujas execuções com as mesmas linhas são juntadas
	// (o reconcile automático, decisão de 2026-11-30).
	dedupe []string
	// overrides: escolhas do portal ainda não gravadas no banco (a
	// aprovação em dry-run), por normalize.DeviceKey; valem sobre as do
	// banco.
	overrides map[string]importer.Override
	// portalExtra: cadastro do portal ainda não gravado no banco (o
	// cadastro em dry-run), somado aos do banco.
	portalExtra []portalsrc.Device
	// provision: a varredura do fim do ciclo (M4.9) põe o provision_device
	// do que falta nas ferramentas na fila; nil sem varredura (comandos
	// manuais, aprovação).
	provision queueProvisions
	// inventory grava o inventário de provisionamento visto pelo ciclo
	// completo (M4.11); nil não grava.
	inventory observeInventory
}

// automaticTriggers são os gatilhos do reconcile do serve: execuções
// repetidas deles não gravam as linhas de novo.
var automaticTriggers = []string{triggerReconcileScheduled, triggerReconcileEvent}

// Espera da trava pelos comandos manuais: o reconcile agendado roda a
// cada poucos minutos e não pode fazer um import manual falhar à toa.
// Variáveis só para os testes encurtarem.
var (
	manualLockWait = 5 * time.Minute
	lockPollEvery  = 2 * time.Second
)

// Gatilhos de um ciclo de importação (import_runs.trigger, migração 00006).
const (
	triggerImport             = "import"
	triggerReconcileScheduled = "reconcile-agendado"
	triggerReconcileEvent     = "reconcile-evento"
	triggerReconcileManual    = "reconcile-manual"
	triggerApproval           = "aprovacao"
)

// openCycleDB abre o banco antes do ciclo. Em apply, gravar no NetBox sem
// conseguir registrar vínculos e pendências deixaria o ciclo pela metade:
// sem o banco, err e nada começa. Em dry-run o banco só guarda a execução
// (ADR 0007): sem ele, db é nil, o ciclo roda assim mesmo e openErr vai no
// código de saída. O prazo é próprio: um banco que não responde não come
// o prazo do ciclo. closeDB sempre pode ser chamada.
func openCycleDB(ctx context.Context, cfg *config.Config, mode model.Mode, log *slog.Logger) (db importStore, closeDB func(), openErr, err error) {
	openCtx, cancel := context.WithTimeout(ctx, openDBTimeout)
	defer cancel()
	s, closeFn, err := openImportStore(openCtx, cfg.DatabaseURL)
	switch {
	case err != nil && mode == model.Apply:
		return nil, func() {}, nil, fmt.Errorf("abrir o banco: %w", err)
	case err != nil:
		log.WarnContext(ctx, "banco indisponível: a execução não será registrada", "erro", err.Error())
		return nil, func() {}, fmt.Errorf("abrir o banco, execução não registrada: %w", err), nil
	}
	return s, closeFn, nil, nil
}

// waitCycleLock pega a trava dos ciclos, esperando até wait (com
// intervalo, R12) se outro ciclo estiver rodando. Sem a trava no prazo:
// errCycleBusy.
func waitCycleLock(ctx context.Context, db importStore, wait time.Duration, log *slog.Logger) (func(), error) {
	deadline := time.Now().Add(wait)
	warned := false
	for {
		release, ok, err := db.TryCycleLock(ctx)
		if err != nil {
			return nil, err
		}
		if ok {
			return release, nil
		}
		if wait <= 0 || time.Now().Add(lockPollEvery).After(deadline) {
			return nil, errCycleBusy
		}
		if !warned {
			log.WarnContext(ctx, "outro ciclo de importação ou reconcile em andamento; aguardando", "ate", wait.String())
			warned = true
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(errCycleBusy, ctx.Err())
		case <-time.After(lockPollEvery):
		}
	}
}

// errCycleBusy: outro ciclo de importação (import ou reconcile) está
// rodando; este não começa.
var errCycleBusy = errors.New("outro ciclo de importação ou reconcile em andamento")

// cycleResult é o que um ciclo fez, para o resumo e para o código de saída.
type cycleResult struct {
	mode    model.Mode
	dir     string
	files   []string
	res     *importer.Result
	applied model.ApplyResult
	failed  []error
	runID   int64
	// view e nb: a visão mesclada e o NetBox lidos pelo ciclo, para quem
	// precisa achar um device pelo IP (cadastro pelo portal).
	view *model.View
	nb   *model.Intended
}

// importCycle lê o Netdisco, o LibreNMS e o NetBox, resolve os conflitos
// (R9), grava as planilhas, aplica o plano no modo dado (R2, ADR 0006) e
// registra no banco do Palantir o que fez (vínculos, pendências e findings
// só em apply; a execução sempre, ADR 0007). db nil: o banco não abriu e
// nada é registrado. O resultado volta mesmo com erro, sempre que o plano
// chegou a ser montado; o erro junta o que falhou.
func importCycle(ctx context.Context, cfg *config.Config, log *slog.Logger, clients *sourceClients, db importStore, opts cycleOpts) (*cycleResult, error) {
	if db != nil {
		// Um ciclo por vez: dois ciclos em apply criariam os mesmos objetos
		// no NetBox ao mesmo tempo.
		release, err := waitCycleLock(ctx, db, opts.waitLock, log)
		if err != nil {
			return nil, err
		}
		defer release()
		// O início é o do ciclo, não o da espera pela trava.
		opts.startedAt = time.Now()
	}
	scope := sources.Scope{Devices: opts.devices}
	names := []string{sourceLibreNMS, sourceNetdisco}
	observers := map[string]sources.Observer{
		sourceNetdisco: clients.netdiscoObserver(cfg, log),
		sourceLibreNMS: clients.librenmsObserver(cfg, log),
	}
	// O NetBox vem inteiro mesmo com --device (o device casa pelo IP com
	// qualquer nome, e IPs e cabos fora do escopo não podem ser
	// duplicados), e é lido ao mesmo tempo que as fontes.
	var (
		nb    *model.Intended
		nbErr error
		nbWG  sync.WaitGroup
	)
	nbWG.Go(func() { nb, nbErr = clients.netbox.SnapshotForImport(ctx) })
	o := observeSources(ctx, names, observers, scope)
	nbWG.Wait()
	obs, failed := o.obs, o.failed
	if len(obs) == 0 {
		return nil, o.err()
	}
	if nbErr != nil {
		return nil, fmt.Errorf("ler o netbox: %w", nbErr)
	}
	// O cadastro do Palantir é a fonte (ADR 0010): no ciclo completo, adota
	// o que só o NetBox tem e desliga o que sumiu dele fora do portal (para
	// ser recriado), antes de os cadastros virarem declarações. Falha só
	// vai para o log: o ciclo segue com o cadastro como está (R11).
	var reg registrySync
	switch {
	case db != nil && scope.All():
		var rerr error
		if reg, rerr = syncRegistry(ctx, db, nb, log); rerr != nil {
			log.WarnContext(ctx, "cadastro não sincronizado com o netbox neste ciclo", "erro", rerr.Error())
		} else if reg.adopted+reg.linked+reg.unlinked+reg.baselined > 0 {
			log.InfoContext(ctx, "cadastro sincronizado com o netbox", "adotados", reg.adopted, "ligados", reg.linked, "a_recriar", reg.unlinked,
				"ponto_de_partida", reg.baselined)
		}
	case db != nil:
		// Ciclo parcial: sem adoção nem religação, mas os campos do portal
		// dos devices do escopo seguem o cadastro do mesmo jeito.
		owned, oerr := ownedRegistry(ctx, db, nb)
		if oerr != nil {
			return nil, oerr
		}
		reg.owned = owned
	}
	// Os cadastros do portal (M4.8) entram depois das fontes: só o que
	// nenhuma delas enxerga vira device observado pela fonte portal.
	declared, pobs, pending := portalDevices(ctx, db, opts.portalExtra, obs, scope, log)
	if pobs != nil {
		obs = append(obs, pobs)
	}
	view := normalize.Merge(obs...)

	overrides, err := loadOverrides(ctx, db)
	if err != nil {
		return nil, err
	}
	for k, o := range opts.overrides {
		if overrides == nil {
			overrides = map[string]importer.Override{}
		}
		overrides[k] = o
	}
	// Só device do cadastro é criado (R0, ADR 0010): o que só as
	// ferramentas veem vira import_device_descoberto, para aprovação.
	owned := make(map[int]netip.Addr, len(reg.owned))
	for _, r := range reg.owned {
		owned[int(*r.NetboxID)] = r.MgmtIp
	}
	res := importer.BuildWith(view, nb, &cfg.Import, importer.Options{Partial: !scope.All(), Overrides: overrides, Declared: declared,
		RequireDeclared: true, Owned: owned})
	// Campos do portal editados direto no NetBox voltam ao cadastro, no
	// mesmo lote e no mesmo modo do ciclo (ADR 0010, R2 e R5).
	undos, undoUnresolved := enforceRegistry(reg.owned, nb, res)
	for _, u := range append(reg.unresolved, undoUnresolved...) {
		res.Unresolved = append(res.Unresolved, u)
		res.Rows = append(res.Rows, importer.Row{Sheet: importer.SheetUnresolved, Object: u.Key, Field: u.Kind, Chosen: u.Detail,
			Action: importer.ActionUnresolved})
	}

	// Só uma leitura completa (todas as fontes, sem --device) pode fechar
	// pendências e findings que sumiram, e contar ausência de conexões. A
	// retirada entra no plano antes das planilhas, para os CSVs e as
	// linhas do banco serem iguais (ADR 0007). Falha ao contar a ausência
	// só vai para o log: o resto do ciclo segue.
	complete := len(failed) == 0 && scope.All()
	if complete {
		absCtx, absCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		if err := trackLinkAbsence(absCtx, db, res, nb, cfg.Reconcile.LinkAbsenceGrace, log); err != nil {
			log.WarnContext(ctx, "ausência das conexões não contada neste ciclo; nada é retirado", "erro", err.Error())
		}
		absCancel()
	}

	var dir string
	var files []string
	if !opts.skipCSV {
		dir = opts.outDir
		if dir == "" {
			dir = filepath.Join(cfg.Import.OutputDir, time.Now().UTC().Format("20060102-150405"))
		}
		var err error
		if files, err = importer.WriteCSV(dir, res); err != nil {
			return nil, err
		}
	}

	applied, applyErr := clients.netbox.Apply(ctx, res.Plan, opts.mode)
	if applyErr != nil && len(applied.Applied) == 0 && len(applied.Failed) == 0 {
		// Lote recusado na validação: nada foi gravado, mas as planilhas,
		// os não resolvidos e as falhas de leitura continuam valendo.
		applyErr = fmt.Errorf("plano recusado pela validação, nada gravado no netbox: %w", applyErr)
	}
	if complete {
		// Só o ciclo completo, com todas as fontes: o de um device
		// (aprovação, --device) ou com uma fonte fora não substitui a foto
		// da rede inteira, que fica com a data do último ciclo bom.
		topoCtx, topoCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		saveTopology(topoCtx, db, view, nb, res.Devices, applied.Applied, log)
		topoCancel()
		vlanCtx, vlanCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		saveVLANPaths(vlanCtx, db, view, cfg.VLANPath.Declared(), log)
		vlanCancel()
	}
	if opts.mode == model.Apply && len(undos) > 0 {
		jCtx, jCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		journalUndos(jCtx, undos, applied, clients.netbox.Journal, log)
		jCancel()
	}
	if opts.mode == model.Apply && db != nil && len(pending) > 0 {
		linkCtx, linkCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		linkPortalDevices(linkCtx, db, pending, &cycleResult{res: res, applied: applied, view: view, nb: nb}, clients.netbox.Journal, log)
		linkCancel()
	}
	var synced *syncSummary
	if opts.provision != nil {
		syncCtx, syncCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		synced = syncDevices(syncCtx, opts.provision, opts.inventory, obs, nb, applied, complete, log)
		syncCancel()
	}
	var dbErr error
	var runID int64
	if db != nil {
		// Prazo próprio: se a importação gastou o prazo gravando no NetBox,
		// os vínculos e pendências do que foi criado ainda entram.
		if opts.mode == model.Apply {
			dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			dbErr = persist(dbCtx, db, log, view, nb, res, applied, complete)
			dbCancel()
		}
		// A execução tem prazo próprio, depois do persist: um persist
		// demorado não a deixa sem tempo para o COPY e a retenção.
		recCtx, recCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		var recErr error
		runID, recErr = recordRun(recCtx, db, importRun{startedAt: opts.startedAt, mode: opts.mode, devices: opts.devices, failed: failed, res: res, applied: applied,
			keep: cfg.Import.RetentionRuns, persistFailed: dbErr != nil, trigger: opts.trigger, dedupe: opts.dedupe, sync: synced})
		recCancel()
		dbErr = errors.Join(dbErr, recErr)
	}
	return &cycleResult{mode: opts.mode, dir: dir, files: files, res: res, applied: applied, failed: failed, runID: runID, view: view, nb: nb},
		errors.Join(applyErr, dbErr, o.err())
}

// portalDevices lê os cadastros ativos do portal (M4.8), mais extra, e
// devolve o que eles declaram, por IP, e a observação da fonte portal com
// os que nenhuma fonte enxerga (nil se nenhum). Cadastro cujo device já
// foi criado fica de fora: o que ele declara só vale na criação, e o
// device do NetBox segue o observado. Falha na leitura só vai para o log:
// sem os cadastros, o ciclo segue como antes (R11) e nada é apagado (R4).
// pending são as linhas do banco no escopo, para linkPortalDevices.
func portalDevices(ctx context.Context, db importStore, extra []portalsrc.Device, obs []*model.Observation, scope sources.Scope,
	log *slog.Logger) (declared map[netip.Addr]importer.Declared, pobs *model.Observation, pending []store.PortalDevice) {
	var rows []store.PortalDevice
	if db != nil {
		var err error
		if rows, err = db.ListActivePortalDevices(ctx); err != nil {
			log.WarnContext(ctx, "devices do portal não lidos; o ciclo segue sem eles", "erro", err.Error())
			rows = nil
		}
	}
	devs := make([]portalsrc.Device, 0, len(rows)+len(extra))
	add := func(d portalsrc.Device) bool {
		if scope.Match(d.Name, d.IP) || scope.Match(portalsrc.DefaultName(d.IP), d.IP) {
			devs = append(devs, d)
			return true
		}
		return false
	}
	for _, r := range rows {
		if r.NetboxID == nil && add(portalDevice(r)) {
			pending = append(pending, r)
		}
	}
	for _, d := range extra {
		add(d)
	}
	if len(devs) == 0 {
		return nil, nil, nil
	}
	return portalsrc.Declared(devs), portalsrc.Observation(devs, obs, time.Now()), pending
}

// portalJournal registra no journal de um device do NetBox.
type portalJournal func(ctx context.Context, deviceID int, kind, msg string, mode model.Mode) error

// linkPortalDevices liga cada cadastro pendente ao device do NetBox com o
// IP dele depois da gravação, qualquer que seja o ciclo (o do cadastro, o
// reconcile agendado, a aprovação de uma pendência): o device criado
// neste ciclo ganha o journal do cadastro; um device que já existia só é
// vinculado. Ligado, o cadastro sai da fonte portal e o device segue o
// NetBox e o observado (R5). Só em apply; falhas vão para o log e o
// próximo ciclo tenta de novo.
func linkPortalDevices(ctx context.Context, db importStore, pending []store.PortalDevice, r *cycleResult, journal portalJournal, log *slog.Logger) {
	for _, row := range pending {
		f := findDevice(r, row.MgmtIp)
		created := 0
		if f.name != "" {
			created = r.applied.Created[model.RefKey(model.KindDevice, f.name)]
		}
		id := created
		if id == 0 {
			id = f.existing
		}
		if id == 0 && f.name != "" && r.nb != nil {
			id = netboxIDOf(r.nb, f.name) // casou pelo nome (device sem IP primário)
		}
		if id == 0 {
			continue
		}
		n32, err := int32Of(id)
		if err == nil {
			err = db.SetPortalDeviceNetBoxID(ctx, store.SetPortalDeviceNetBoxIDParams{NetboxID: &n32, ID: row.ID})
		}
		if err != nil {
			log.WarnContext(ctx, "vincular o cadastro do portal ao device do netbox", "cadastro", row.ID, "netbox_id", id, "erro", err.Error())
			continue
		}
		log.InfoContext(ctx, "cadastro do portal vinculado ao device do netbox", "cadastro", row.ID, "device", f.name, "netbox_id", id, "criado", created > 0)
		if created == 0 {
			continue
		}
		msg := fmt.Sprintf("Cadastrado por %s no Palantir (cadastro #%d do portal), perfil %s.", row.CreatedBy, row.ID, str(row.CredentialProfile))
		if jerr := journal(ctx, created, netbox.JournalInfo, msg, model.Apply); jerr != nil {
			log.WarnContext(ctx, "journal do cadastro no netbox", "device", f.name, "erro", jerr.Error())
		}
	}
}

// portalDevice converte a linha do banco.
func portalDevice(r store.PortalDevice) portalsrc.Device {
	return portalsrc.Device{IP: r.MgmtIp, Name: str(r.Name), Platform: str(r.Platform), Model: str(r.Model),
		Site: str(r.Site), Role: str(r.Role), Profile: str(r.CredentialProfile), Description: str(r.Description), By: r.CreatedBy,
		Unmonitored: !r.Monitored}
}

// str devolve o texto de uma coluna que aceita NULL ("" para NULL).
func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// loadOverrides lê as escolhas de site e role feitas no portal (M4.3). Sem
// banco (dry-run com o banco fora), nenhuma.
func loadOverrides(ctx context.Context, db importStore) (map[string]importer.Override, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := db.ListImportOverrides(ctx)
	if err != nil {
		return nil, fmt.Errorf("ler as aprovações do portal: %w", err)
	}
	out := make(map[string]importer.Override, len(rows))
	for _, r := range rows {
		o := importer.Override{By: r.DecidedBy}
		if r.Site != nil {
			o.Site = *r.Site
		}
		if r.Role != nil {
			o.Role = *r.Role
		}
		out[r.Device] = o
	}
	return out, nil
}

// saveTopology guarda a foto da topologia para o mapa físico (M4.4): cabos
// do NetBox (com os criados neste ciclo), enlaces observados e estado das
// portas, também em dry-run
// (é o banco do Palantir, como na ADR 0007). Falha só vai para o log: o
// mapa fica com a foto anterior e o ciclo segue.
func saveTopology(ctx context.Context, db importStore, view *model.View, nb *model.Intended, names map[string]string, applied []model.Change, log *slog.Logger) {
	if db == nil {
		return
	}
	snap := topology.Build(view, nb, names, applied, time.Now())
	raw, err := json.Marshal(snap)
	if err == nil {
		err = db.ReplaceTopologySnapshot(ctx, store.ReplaceTopologySnapshotParams{Payload: raw, DeviceCount: int32(min(len(snap.Devices), math.MaxInt32))}) // #nosec G115 -- limitado acima
	}
	if err != nil {
		log.WarnContext(ctx, "foto da topologia não gravada; o mapa fica com a anterior", "erro", err.Error())
	}
}

// saveVLANPaths calcula e guarda os caminhos de VLAN do ciclo (M6.1) e os
// findings de VLAN (M6.2), também em dry-run (é o banco do Palantir, como
// a foto da topologia). Falha só vai para o log: ficam os caminhos e os
// findings do ciclo anterior e o ciclo segue (R11).
func saveVLANPaths(ctx context.Context, db importStore, view *model.View, declared []model.VLANOrigin, log *slog.Logger) {
	if db == nil {
		return
	}
	paths := vlanpath.Compute(view, declared)
	raw, err := json.Marshal(paths)
	if err == nil {
		err = db.ReplaceVLANPaths(ctx, raw)
	}
	if err != nil {
		log.WarnContext(ctx, "caminhos de VLAN não gravados; ficam os do ciclo anterior", "erro", err.Error())
	} else {
		log.InfoContext(ctx, "caminhos de VLAN calculados", "vlans", len(paths))
	}
	findings := vlanpath.Findings(view, paths)
	if err := saveVLANFindings(ctx, db, findings, len(view.Failures) == 0); err != nil {
		log.WarnContext(ctx, "findings de VLAN não gravados por inteiro; os abertos não foram fechados", "erro", err.Error())
		return
	}
	log.InfoContext(ctx, "findings de VLAN conferidos", "abertos", len(findings))
}

// saveVLANFindings abre (ou atualiza) os findings de VLAN do ciclo e, com
// todos gravados e nenhum device com falha de leitura (closeStale), fecha
// os de origem vlanpath que não apareceram (R3). Com falha de leitura não
// se sabe se o problema sumiu: nada é fechado.
func saveVLANFindings(ctx context.Context, db importStore, findings []vlanpath.Finding, closeStale bool) error {
	seen := map[string][]string{}
	var errs []error
	for _, f := range findings {
		detail, err := json.Marshal(f.Detail)
		if err == nil {
			err = db.UpsertFinding(ctx, store.UpsertFindingParams{Kind: f.Kind, Severity: f.Severity, ObjectKey: f.ObjectKey, Detail: detail})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("finding %s %s: %w", f.Kind, f.ObjectKey, err))
			continue
		}
		seen[f.Kind] = append(seen[f.Kind], f.ObjectKey)
	}
	if len(errs) > 0 || !closeStale {
		return errors.Join(errs...)
	}
	for _, kind := range vlanpath.Kinds {
		keys := seen[kind]
		if keys == nil {
			keys = []string{}
		}
		if _, err := db.ResolveStaleFindings(ctx, store.ResolveStaleFindingsParams{Kind: kind, Origin: vlanpath.FindingOrigin, Seen: keys}); err != nil {
			errs = append(errs, fmt.Errorf("fechar findings %s: %w", kind, err))
		}
	}
	return errors.Join(errs...)
}

// trackLinkAbsence conta a ausência das conexões ativas do NetBox que a
// leitura podia ver (importer.Result.Presence) e põe no plano a retirada
// (decommissioning) das que passaram de grace sem ser vistas (M4.7, R4).
// Também em dry-run: é o banco do Palantir, e o modo decide só a gravação
// no NetBox. Sem banco, nada é contado nem retirado.
func trackLinkAbsence(ctx context.Context, db importStore, res *importer.Result, nb *model.Intended, grace time.Duration, log *slog.Logger) error {
	if db == nil {
		return nil
	}
	// Listas vazias, nunca nil: nil vira NULL no PostgreSQL e o
	// "= ANY(NULL)" não apaga nada.
	present, absent, known := []string{}, []string{}, []string{}
	for k, seen := range res.Presence {
		if seen {
			present = append(present, k)
		} else {
			absent = append(absent, k)
		}
	}
	for _, l := range nb.Links {
		if l.Status == model.LinkConnected {
			known = append(known, importer.ConnectionKey(l))
		}
	}
	// A contagem de uma conexão de device que falhou neste ciclo não zera:
	// só sai a linha de conexão vista de novo ou que não existe mais ativa.
	if _, err := db.ClearLinkAbsences(ctx, present); err != nil {
		return fmt.Errorf("ausência das conexões: %w", err)
	}
	if _, err := db.PruneLinkAbsences(ctx, known); err != nil {
		return fmt.Errorf("ausência das conexões: %w", err)
	}
	if len(absent) > 0 {
		if err := db.MarkLinksAbsent(ctx, absent); err != nil {
			return fmt.Errorf("ausência das conexões: %w", err)
		}
	}
	old, err := db.LinksAbsentSince(ctx, pgtype.Timestamptz{Time: time.Now().Add(-grace), Valid: true})
	if err != nil {
		return fmt.Errorf("ausência das conexões: %w", err)
	}
	n := len(res.Plan.Changes)
	importer.RetireLinks(res, nb, old)
	if retired := len(res.Plan.Changes) - n; retired > 0 {
		log.InfoContext(ctx, "conexões ausentes além da carência: retiradas (decommissioning, sem apagar)", "quantidade", retired, "carencia", grace.String())
	}
	return nil
}
