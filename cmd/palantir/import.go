package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// importStore é o que a importação grava no banco do Palantir (M2.4).
type importStore interface {
	UpsertIDMap(ctx context.Context, arg store.UpsertIDMapParams) (store.IDMap, error)
	GetDeviceIDMapByNetBoxID(ctx context.Context, netboxID *int32) (store.IDMap, error)
	GetIDMap(ctx context.Context, arg store.GetIDMapParams) (store.IDMap, error)
	UpsertPendingItem(ctx context.Context, arg store.UpsertPendingItemParams) error
	ResolveStalePendingItems(ctx context.Context, arg store.ResolveStalePendingItemsParams) (int64, error)
	UpsertFinding(ctx context.Context, arg store.UpsertFindingParams) error
	ResolveStaleFindings(ctx context.Context, arg store.ResolveStaleFindingsParams) (int64, error)
	// RecordImportRun grava a execução e as linhas dela numa transação
	// (ADR 0007); o RunID das linhas é preenchido com o da execução. Na
	// mesma transação, ficam só as keep execuções mais recentes.
	RecordImportRun(ctx context.Context, run store.InsertImportRunParams, rows []store.InsertImportRowsParams, keep int32) (int64, error)
}

// pgImportStore é o importStore sobre o pool do banco.
type pgImportStore struct {
	*store.Queries
	pool *pgxpool.Pool
}

func (p pgImportStore) RecordImportRun(ctx context.Context, run store.InsertImportRunParams, rows []store.InsertImportRowsParams, keep int32) (int64, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("abrir transação: %w", err)
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()
	q := store.New(tx)
	id, err := q.InsertImportRun(ctx, run)
	if err != nil {
		return 0, fmt.Errorf("gravar a execução: %w", err)
	}
	for i := range rows {
		rows[i].RunID = id
	}
	if _, err := q.InsertImportRows(ctx, rows); err != nil {
		return 0, fmt.Errorf("gravar as linhas da execução: %w", err)
	}
	if _, err := q.DeleteOldImportRuns(ctx, keep); err != nil {
		return 0, fmt.Errorf("retenção das execuções: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("gravar a execução: %w", err)
	}
	return id, nil
}

// openImportStore abre o banco; substituída nos testes.
var openImportStore = func(ctx context.Context, databaseURL string) (importStore, func(), error) {
	pool, err := store.Connect(ctx, databaseURL)
	if err != nil {
		return nil, nil, err
	}
	return pgImportStore{Queries: store.New(pool), pool: pool}, pool.Close, nil
}

// runImport lê o Netdisco e o LibreNMS, resolve os conflitos e cadastra no
// NetBox o que as fontes informam, sem revisão manual (ADR 0006). Em
// dry-run, o padrão, nada é gravado no NetBox (R2): só as planilhas CSV e,
// no banco do Palantir, a execução e as linhas delas (ADR 0007).
func runImport(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) > 0 && args[0] == "report" {
		return runImportReport(ctx, args[1:], stdout)
	}
	fs := newFlagSet("import", stdout)
	var cf configFlags
	cf.register(fs)
	apply := fs.Bool("apply", false, "grava no NetBox (padrão: modes.import da configuração, dry-run se ausente)")
	dryRun := fs.Bool("dry-run", false, "força a simulação, mesmo com modes.import: apply")
	out := fs.String("out", "", "diretório das planilhas CSV (padrão: import.output_dir/<data-hora>)")
	timeout := fs.Duration("timeout", 30*time.Minute, "prazo total da importação")
	var devices listFlag
	fs.Var(&devices, "device", "device por nome ou IP de gerência (repetível; padrão: todos)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return usageError{fmt.Errorf("--timeout %s inválido: deve ser maior que zero", *timeout)}
	}
	if *apply && *dryRun {
		return usageError{errors.New("--apply e --dry-run juntos: escolha um")}
	}
	cfg, err := cf.load()
	if err != nil {
		return err
	}
	// Gravar exige --apply ou modes.import: apply na configuração (R2,
	// ADR 0004); --dry-run sempre simula.
	mode := cfg.Modes.Import
	switch {
	case *dryRun:
		mode = model.DryRun
	case *apply:
		mode = model.Apply
	}
	log := newLogger(os.Stderr, cfg.Env).With("component", "import", "mode", string(mode))
	clients, err := newSourceClients(cfg, log, roleCLI)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	startedAt := time.Now()

	// Banco antes de tudo: em apply, gravar no NetBox sem conseguir
	// registrar vínculos e pendências deixaria a importação pela metade.
	// Em dry-run o banco só guarda a execução (ADR 0007): sem ele, as
	// planilhas saem assim mesmo e o comando termina com erro.
	var db importStore
	var openErr error
	// Prazo próprio: um banco que não responde não come o --timeout da
	// importação nem atrasa a leitura das fontes.
	openCtx, openCancel := context.WithTimeout(ctx, openDBTimeout)
	s, closeDB, err := openImportStore(openCtx, cfg.DatabaseURL)
	openCancel()
	switch {
	case err != nil && mode == model.Apply:
		return fmt.Errorf("abrir o banco: %w", err)
	case err != nil:
		openErr = fmt.Errorf("abrir o banco, execução não registrada: %w", err)
		log.WarnContext(ctx, "banco indisponível: a execução não será registrada", "erro", err.Error())
	default:
		defer closeDB()
		db = s
	}

	scope := sources.Scope{Devices: devices}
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
		return o.err()
	}
	view := normalize.Merge(obs...)

	if nbErr != nil {
		return fmt.Errorf("ler o netbox: %w", nbErr)
	}
	build := importer.Build
	if !scope.All() {
		build = importer.BuildPartial
	}
	res := build(view, nb, &cfg.Import)

	dir := *out
	if dir == "" {
		dir = filepath.Join(cfg.Import.OutputDir, time.Now().UTC().Format("20060102-150405"))
	}
	files, err := importer.WriteCSV(dir, res)
	if err != nil {
		return err
	}

	applied, applyErr := clients.netbox.Apply(ctx, res.Plan, mode)
	if applyErr != nil && len(applied.Applied) == 0 && len(applied.Failed) == 0 {
		// Lote recusado na validação: nada foi gravado, mas as planilhas,
		// os não resolvidos e as falhas de leitura continuam valendo.
		applyErr = fmt.Errorf("plano recusado pela validação, nada gravado no netbox: %w", applyErr)
	}
	// Só uma leitura completa (todas as fontes, sem --device) pode fechar
	// pendências e findings que sumiram.
	complete := len(failed) == 0 && scope.All()
	dbErr := openErr
	var runID int64
	if db != nil {
		// Prazo próprio: se a importação gastou o --timeout gravando no
		// NetBox, os vínculos e pendências do que foi criado ainda entram.
		if mode == model.Apply {
			dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			dbErr = persist(dbCtx, db, log, view, nb, res, applied, complete)
			dbCancel()
		}
		// A execução tem prazo próprio, depois do persist: um persist
		// demorado não a deixa sem tempo para o COPY e a retenção.
		recCtx, recCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		var recErr error
		runID, recErr = recordRun(recCtx, db, importRun{startedAt: startedAt, mode: mode, devices: devices, failed: failed, res: res, applied: applied,
			keep: cfg.Import.RetentionRuns, persistFailed: dbErr != nil})
		recCancel()
		dbErr = errors.Join(dbErr, recErr)
	}

	if err := printImport(stdout, mode, dir, files, res, applied, failed); err != nil {
		return err
	}
	if runID > 0 {
		fmt.Fprintf(stdout, "Execução registrada: #%d\n", runID)
	}
	return errors.Join(applyErr, dbErr, o.err())
}

// importRun é o que recordRun grava de uma execução.
type importRun struct {
	startedAt time.Time
	mode      model.Mode
	devices   []string
	failed    []error
	res       *importer.Result
	applied   model.ApplyResult
	// keep é import.retention_runs.
	keep int
	// persistFailed: vínculos, pendências ou findings não foram todos
	// gravados (apply); fica no resumo da execução.
	persistFailed bool
}

// openDBTimeout limita abrir o banco no começo da importação.
const openDBTimeout = 15 * time.Second

// recordRun grava a execução e as linhas das planilhas no banco do Palantir
// (ADR 0007), também em dry-run: não é gravação externa (R2). As linhas
// mantêm a ordem de Result.Rows, a mesma dos CSVs.
func recordRun(ctx context.Context, db importStore, r importRun) (int64, error) {
	scope := "all"
	if len(r.devices) > 0 {
		scope = "device:" + strings.Join(r.devices, ",")
	}
	failed := make([]string, 0, len(r.failed))
	for _, e := range r.failed {
		failed = append(failed, e.Error())
	}
	summary, err := json.Marshal(map[string]any{
		"mudancas": len(r.res.Plan.Changes), "gravadas": len(r.applied.Applied), "nao_gravadas": len(r.applied.Failed),
		"nao_resolvidos": len(r.res.Unresolved), "linhas": len(r.res.Rows), "falha_no_banco": r.persistFailed,
	})
	if err != nil {
		return 0, fmt.Errorf("resumo da execução: %w", err)
	}
	if len(r.res.Rows) > math.MaxInt32 {
		return 0, errors.New("registrar a execução: linhas demais")
	}
	if r.keep < 1 || r.keep > math.MaxInt32 {
		return 0, fmt.Errorf("registrar a execução: retenção %d inválida", r.keep)
	}
	rows := make([]store.InsertImportRowsParams, 0, len(r.res.Rows))
	for i, row := range r.res.Rows {
		c := importer.Clean
		rows = append(rows, store.InsertImportRowsParams{Seq: int32(i), Sheet: row.Sheet, Object: c(row.Object), Field: c(row.Field), //nolint:gosec // limite conferido acima
			Netbox: c(row.NetBox), Netdisco: c(row.Netdisco), Librenms: c(row.LibreNMS), Chosen: c(row.Chosen), Rule: c(row.Reason), Action: c(row.Action)})
	}
	id, err := db.RecordImportRun(ctx, store.InsertImportRunParams{
		StartedAt: pgtype.Timestamptz{Time: r.startedAt, Valid: true}, Mode: string(r.mode), Scope: scope,
		FailedSources: failed, Summary: summary,
	}, rows, int32(r.keep)) //nolint:gosec // limite conferido acima
	if err != nil {
		return 0, fmt.Errorf("registrar a execução: %w", err)
	}
	return id, nil
}

const importPendingPrefix = "import_"

// findingOrigin marca os findings collect_failed abertos pela importação
// (leitura do Netdisco e do LibreNMS): só esses ela fecha, não os de outros
// fluxos, como a coleta direta.
const findingOrigin = "import"

// persist grava no banco os vínculos entre as ferramentas (id_map, M2.4),
// os itens não resolvidos (pending_items) e as falhas de leitura por
// device (finding collect_failed, R11).
func persist(ctx context.Context, db importStore, log *slog.Logger, view *model.View, nb *model.Intended,
	res *importer.Result, applied model.ApplyResult, complete bool) error {
	var errs []error
	ids := map[string]int{}
	for _, d := range nb.Devices {
		ids[d.Name] = d.IDs.NetBox
	}
	for k, id := range applied.Created {
		if name, ok := strings.CutPrefix(k, model.KindDevice+":"); ok {
			ids[name] = id
		}
	}
	for _, d := range view.Devices {
		key, ok := res.Devices[d.Name]
		if !ok {
			continue // não resolvido: sem vínculo
		}
		id, ok := ids[key]
		if !ok {
			continue // criação falhou: sem id
		}
		// Mesma chave do provisionamento: a linha de um device excluído com o
		// mesmo nome não é tomada pelo novo.
		idKey, err := store.DeviceIDMapKey(ctx, db, model.KindDevice, key, int32Ptr(id))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		p := store.UpsertIDMapParams{Kind: model.KindDevice, CanonicalKey: idKey, NetboxID: int32Ptr(id), LibrenmsID: int32Ptr(d.IDs.LibreNMS)}
		if d.IDs.NetdiscoIP.IsValid() {
			p.NetdiscoKey = new(d.IDs.NetdiscoIP.String())
		}
		if _, err := db.UpsertIDMap(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("id_map %s: %w", key, err))
		}
	}

	seen := make([]string, 0, len(res.Unresolved))
	for _, u := range res.Unresolved {
		detail, _ := json.Marshal(map[string]string{"detalhe": u.Detail})
		if err := db.UpsertPendingItem(ctx, store.UpsertPendingItemParams{Kind: u.Kind, ObjectKey: u.Key, ObservedValue: detail, Source: "import"}); err != nil {
			errs = append(errs, fmt.Errorf("pendência %s %s: %w", u.Kind, u.Key, err))
		}
		seen = append(seen, u.Kind+"|"+u.Key)
	}
	failedDevs := make([]string, 0, len(view.Failures))
	for _, f := range view.Failures {
		detail, _ := json.Marshal(map[string]string{"erro": f.Error, "origem": findingOrigin})
		if err := db.UpsertFinding(ctx, store.UpsertFindingParams{Kind: "collect_failed", Severity: "warning", ObjectKey: f.Device, Detail: detail}); err != nil {
			errs = append(errs, fmt.Errorf("finding %s: %w", f.Device, err))
		}
		failedDevs = append(failedDevs, f.Device)
	}
	// Device que não pôde ser lido não gera item nesta execução: com falha
	// de leitura, as pendências antigas não são fechadas (não se sabe se o
	// problema sumiu). Os findings collect_failed se fecham pelo que leu.
	if complete && len(errs) == 0 && len(view.Failures) == 0 {
		n, err := db.ResolveStalePendingItems(ctx, store.ResolveStalePendingItemsParams{KindPrefix: importPendingPrefix, Seen: seen})
		if err != nil {
			errs = append(errs, fmt.Errorf("fechar pendências: %w", err))
		} else if n > 0 {
			log.InfoContext(ctx, "pendências da importação resolvidas", "quantidade", n)
		}
	}
	if complete && len(errs) == 0 {
		if _, err := db.ResolveStaleFindings(ctx, store.ResolveStaleFindingsParams{Kind: "collect_failed", Origin: findingOrigin, Seen: failedDevs}); err != nil {
			errs = append(errs, fmt.Errorf("fechar findings: %w", err))
		}
	}
	return errors.Join(errs...)
}

func int32Ptr(n int) *int32 {
	if n <= 0 || n > 1<<31-1 {
		return nil
	}
	v := int32(n) //nolint:gosec // limite conferido acima
	return &v
}

// printImport imprime o resumo: mudanças por tipo e operação, itens não
// resolvidos e onde ficaram as planilhas.
func printImport(w io.Writer, mode model.Mode, dir string, files []string, res *importer.Result, applied model.ApplyResult, failed []error) error {
	count := map[string]int{}
	objects := map[string]map[string]bool{}
	for _, c := range res.Plan.Changes {
		k := c.Kind + " " + string(c.Op)
		count[k]++
		if objects[k] == nil {
			objects[k] = map[string]bool{}
		}
		objects[k][c.Key] = true
	}
	fmt.Fprintf(w, "Importação (%s)\n\n", mode)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Objeto\tOperação\tObjetos\tCampos")
	for _, k := range slices.Sorted(maps.Keys(count)) {
		kind, op, _ := strings.Cut(k, " ")
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\n", kind, op, len(objects[k]), count[k])
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(count) == 0 {
		fmt.Fprintln(w, "(nada a mudar: o NetBox já reflete o observado)")
	}
	switch mode {
	case model.DryRun:
		fmt.Fprintln(w, "\nDry-run: nada foi gravado no NetBox. Use --apply para gravar.")
	default:
		fmt.Fprintf(w, "\nGravadas: %d mudanças. Não gravadas: %d.\n", len(applied.Applied), len(applied.Failed))
		printFailures(w, applied.Failed)
	}
	fmt.Fprintf(w, "Não resolvidos: %d\n", len(res.Unresolved))
	for _, u := range res.Unresolved {
		fmt.Fprintf(w, "  - %s %s: %s\n", u.Kind, u.Key, u.Detail)
	}
	for _, e := range failed {
		fmt.Fprintf(w, "Fonte indisponível: %v\n", e)
	}
	fmt.Fprintf(w, "Planilhas: %s (%d arquivos)\n", dir, len(files))
	return nil
}

// printFailures mostra uma linha por objeto e operação que o NetBox recusou,
// com cada motivo diferente, e resume o resto: as falhas em cascata
// (interfaces de um device que não foi criado, IPs dessas interfaces) numa
// contagem por objeto de origem, e as não tentadas (prazo esgotado) num
// total. Assim o erro real não se perde entre milhares de linhas.
func printFailures(w io.Writer, failed []model.FailedChange) {
	type obj struct{ kind, key, op string }
	var roots []obj
	rootErrs := map[obj][]string{}
	byRef := map[string]map[obj]bool{}
	notTried := map[obj]bool{}
	for _, f := range failed {
		o := obj{f.Kind, f.Key, string(f.Op)}
		if _, ref, ok := strings.Cut(f.Error, netbox.RefErrorPrefix); ok {
			if byRef[ref] == nil {
				byRef[ref] = map[obj]bool{}
			}
			byRef[ref][o] = true
			continue
		}
		if strings.HasPrefix(f.Error, netbox.NotTriedPrefix) {
			notTried[o] = true
			continue
		}
		if _, seen := rootErrs[o]; !seen {
			roots = append(roots, o)
		}
		if !slices.Contains(rootErrs[o], f.Error) {
			rootErrs[o] = append(rootErrs[o], f.Error)
		}
	}
	for _, o := range roots {
		fmt.Fprintf(w, "  - %s %s (%s): %s\n", o.kind, o.key, o.op, strings.Join(rootErrs[o], "; "))
	}
	// Dependente é quem não falhou por conta própria; cada um conta uma vez,
	// na referência que apareceu primeiro em ordem alfabética.
	counted := map[obj]bool{}
	perRef := map[string]int{}
	for _, ref := range slices.Sorted(maps.Keys(byRef)) {
		for o := range byRef[ref] {
			if _, isRoot := rootErrs[o]; isRoot || counted[o] {
				continue
			}
			counted[o] = true
			perRef[ref]++
		}
	}
	if len(counted) > 0 {
		fmt.Fprintf(w, "  Dependentes não gravados: %d objetos, por depender de um objeto que falhou:\n", len(counted))
		refs := slices.Sorted(maps.Keys(perRef))
		slices.SortStableFunc(refs, func(a, b string) int { return perRef[b] - perRef[a] })
		const maxRefs = 10
		for i, ref := range refs {
			if i == maxRefs {
				fmt.Fprintf(w, "    ... e mais %d\n", len(refs)-maxRefs)
				break
			}
			fmt.Fprintf(w, "    %s: %d\n", ref, perRef[ref])
		}
	}
	if len(notTried) > 0 {
		fmt.Fprintf(w, "  Não tentados: %d objetos (o prazo acabou; aumente --timeout ou rode de novo)\n", len(notTried))
	}
}
