package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// approvalLockWait é quanto a aprovação espera outro ciclo terminar.
// approvalTimeout é o prazo da aprovação inteira: ela não é cancelada se
// o navegador fechar no meio (o ciclo poderia parar no meio da gravação).
var (
	approvalLockWait = 60 * time.Second
	approvalTimeout  = 10 * time.Minute
)

// decisionStore é o que as decisões leem e gravam no banco do Palantir.
type decisionStore interface {
	GetPendingItem(ctx context.Context, id int64) (store.PendingItem, error)
	PendingItemsByObject(ctx context.Context, keys []string) ([]store.PendingItem, error)
	SetPendingException(ctx context.Context, arg store.SetPendingExceptionParams) (int64, error)
	ReopenPendingItem(ctx context.Context, arg store.ReopenPendingItemParams) (int64, error)
	MarkPendingApplied(ctx context.Context, arg store.MarkPendingAppliedParams) (int64, error)
	UpsertImportOverride(ctx context.Context, arg store.UpsertImportOverrideParams) error
	CreateRegistryDevice(ctx context.Context, arg store.CreateRegistryDeviceParams) (store.PortalDevice, error)
}

// decisions é o portal.Decider do serve (M4.3).
type decisions struct {
	db   decisionStore
	mode model.Mode // modes.approve_pending
	// modeFn, se não for nil, lê modes.approve_pending a cada aprovação
	// (configuração no banco, M4.10).
	modeFn func() model.Mode
	log    *slog.Logger
	// catalog lista sites e roles do NetBox.
	catalog func(ctx context.Context) (sites, roles []model.CatalogItem, err error)
	// cycle roda o ciclo da importação só do device, com o override e,
	// em dry-run, o cadastro ainda não gravado (extra).
	cycle func(ctx context.Context, device string, ov map[string]importer.Override, extra []portalsrc.Device, mode model.Mode) (*cycleResult, error)
	// journal registra a aprovação no journal do device (R2: só em apply).
	journal func(ctx context.Context, deviceID int, msg string, mode model.Mode) error
	// enqueueProvision põe o provision_device na fila de novo.
	enqueueProvision func(ctx context.Context, netboxID int) (bool, error)
	// creds guarda as credenciais do descoberto aprovado (nil: sem a chave
	// mestra).
	creds deviceCreds
}

var _ portal.Decider = (*decisions)(nil)

// live devolve uma cópia com o modo vigente: a operação inteira usa o mesmo
// modo, mesmo que ele mude no meio.
func (d *decisions) live() *decisions {
	if d.modeFn == nil {
		return d
	}
	c := *d
	c.mode = d.modeFn()
	return &c
}

// approvable são os kinds que a aprovação resolve: device novo sem site
// ou sem role.
var approvable = []string{importer.UnresolvedNoSite, importer.UnresolvedNoRole, importer.UnresolvedDiscovered}

func decisionErr(status int, format string, a ...any) error {
	return &portal.DecisionError{Status: status, Msg: fmt.Sprintf(format, a...)}
}

func (d *decisions) pending(ctx context.Context, id int64) (store.PendingItem, error) {
	p, err := d.db.GetPendingItem(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, decisionErr(http.StatusNotFound, "pendência #%d não existe", id)
	}
	if err != nil {
		return p, fmt.Errorf("ler a pendência %d: %w", id, err)
	}
	return p, nil
}

func (d *decisions) Choices(ctx context.Context) (sites, roles []portal.Choice, err error) {
	s, r, err := d.catalog(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("sites e roles do netbox: %w", err)
	}
	conv := func(items []model.CatalogItem) []portal.Choice {
		out := make([]portal.Choice, 0, len(items))
		for _, i := range items {
			out = append(out, portal.Choice{Slug: i.Slug, Name: i.Name})
		}
		return out
	}
	return conv(s), conv(r), nil
}

func (d *decisions) Exception(ctx context.Context, id int64, user string) (string, error) {
	p, err := d.pending(ctx, id)
	if err != nil {
		return "", err
	}
	n, err := d.db.SetPendingException(ctx, store.SetPendingExceptionParams{ID: id, DecidedBy: user})
	if err != nil {
		return "", fmt.Errorf("exceção da pendência %d: %w", id, err)
	}
	if n == 0 {
		return "", decisionErr(http.StatusConflict, "a pendência #%d não está aberta (%s)", id, p.Status)
	}
	d.log.InfoContext(ctx, "pendência marcada como exceção", "usuario", user, "pendencia", id, "kind", p.Kind, "objeto", p.ObjectKey)
	return fmt.Sprintf("pendência #%d marcada como exceção", id), nil
}

func (d *decisions) Reopen(ctx context.Context, id int64, user string) (string, error) {
	p, err := d.pending(ctx, id)
	if err != nil {
		return "", err
	}
	n, err := d.db.ReopenPendingItem(ctx, store.ReopenPendingItemParams{ID: id, DecidedBy: user})
	if err != nil {
		return "", fmt.Errorf("reabrir a pendência %d: %w", id, err)
	}
	if n == 0 {
		return "", decisionErr(http.StatusConflict, "a pendência #%d não é uma exceção (%s)", id, p.Status)
	}
	d.log.InfoContext(ctx, "pendência reaberta", "usuario", user, "pendencia", id, "kind", p.Kind, "objeto", p.ObjectKey)
	return fmt.Sprintf("pendência #%d reaberta", id), nil
}

func (d *decisions) Retry(ctx context.Context, id int64, user string) (string, error) {
	p, err := d.pending(ctx, id)
	if err != nil {
		return "", err
	}
	if p.Kind != provision.PendingFailed {
		return "", decisionErr(http.StatusConflict, "só um provisionamento que falhou (%s) pode ser repetido", provision.PendingFailed)
	}
	if p.Status != "open" {
		return "", decisionErr(http.StatusConflict, "a pendência #%d não está aberta (%s)", id, p.Status)
	}
	netboxID, ok := strings.CutPrefix(p.ObjectKey, "netbox-device:")
	devID, err := strconv.Atoi(netboxID)
	if !ok || err != nil || devID <= 0 {
		return "", decisionErr(http.StatusConflict, "pendência #%d sem o id do device no NetBox", id)
	}
	queued, err := d.enqueueProvision(ctx, devID)
	if err != nil {
		return "", err
	}
	d.log.InfoContext(ctx, "provisionamento repetido pelo portal", "usuario", user, "pendencia", id, "netbox_id", devID)
	if !queued {
		return fmt.Sprintf("o provisionamento do device %d já está rodando; a pendência fecha quando ele der certo", devID), nil
	}
	return fmt.Sprintf("provisionamento do device %d na fila; a pendência fecha quando ele der certo", devID), nil
}

// Approve cria o device novo com o site e a role escolhidos. Em apply, a
// escolha fica em import_overrides (os próximos ciclos a usam até o device
// existir) e o device ganha um registro no journal com quem aprovou; em
// dry-run, nada é gravado (R2) e a resposta diz o que seria criado. O
// descoberto entra no cadastro com a credencial SNMP da escolha (R7).
func (d *decisions) Approve(ctx context.Context, id int64, user string, a portal.Approval) (string, error) {
	d = d.live()
	site, role := a.Site, a.Role
	p, err := d.pending(ctx, id)
	if err != nil {
		return "", err
	}
	switch {
	case !slices.Contains(approvable, p.Kind):
		return "", decisionErr(http.StatusConflict, "pendência do tipo %s não se aprova: corrija no NetBox ou marque como exceção", p.Kind)
	case p.Status != "open":
		return "", decisionErr(http.StatusConflict, "a pendência #%d não está aberta (%s)", id, p.Status)
	}
	site, role = strings.TrimSpace(site), strings.TrimSpace(role)
	switch {
	case p.Kind == importer.UnresolvedNoSite && site == "":
		return "", decisionErr(http.StatusBadRequest, "escolha o site")
	case p.Kind == importer.UnresolvedNoRole && role == "":
		return "", decisionErr(http.StatusBadRequest, "escolha a role")
	}
	sites, roles, err := d.catalog(ctx)
	if err != nil {
		return "", fmt.Errorf("sites e roles do netbox: %w", err)
	}
	has := func(items []model.CatalogItem, slug string) bool {
		return slices.ContainsFunc(items, func(i model.CatalogItem) bool { return i.Slug == slug })
	}
	if site != "" && !has(sites, site) {
		return "", decisionErr(http.StatusBadRequest, "site %q não existe no NetBox", site)
	}
	if role != "" && !has(roles, role) {
		return "", decisionErr(http.StatusBadRequest, "role %q não existe no NetBox", role)
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalTimeout)
	defer cancel()
	key := normalize.DeviceKey(p.ObjectKey)
	ov := importer.Override{Site: site, Role: role, By: user}
	var extra []portalsrc.Device
	var registered *store.PortalDevice
	if p.Kind == importer.UnresolvedDiscovered {
		// Device que só as ferramentas viam: aprovado, entra no cadastro
		// (R0, ADR 0010) e vira um device legítimo. Em dry-run o cadastro
		// só vale para este ciclo.
		dev, derr := discoveredDevice(p, site, role, user)
		if derr != nil {
			return "", derr
		}
		cp, cerr := planCreds(a.Creds, nil, true)
		if cerr != nil {
			return "", cerr
		}
		if d.creds == nil {
			return "", decisionErr(http.StatusServiceUnavailable, "credenciais indisponíveis: o serviço subiu sem a chave mestra (palantir secret init-key)")
		}
		if d.mode == model.Apply {
			row, cerr := d.db.CreateRegistryDevice(ctx, store.CreateRegistryDeviceParams{MgmtIp: dev.IP, Name: nonEmpty(dev.Name),
				Platform: nonEmpty(dev.Platform), Model: nonEmpty(dev.Model), Site: nonEmpty(site), Role: nonEmpty(role),
				Monitored: true, Origin: originDiscovered, UserName: user})
			if uniqueViolation(cerr) {
				return "", decisionErr(http.StatusConflict, "o IP %s já está no cadastro do Palantir", dev.IP)
			}
			if cerr != nil {
				return "", fmt.Errorf("cadastrar %s no palantir: %w", p.ObjectKey, cerr)
			}
			registered = &row
			d.log.InfoContext(ctx, "device descoberto aprovado e cadastrado no palantir", "usuario", user, "pendencia", id, "device", p.ObjectKey, "cadastro", row.ID)
			// A credencial vai antes do ciclo: o provisionamento já a acha.
			if serr := d.creds.Save(ctx, row.ID, cp.save, user); serr != nil {
				d.log.WarnContext(ctx, "credencial do descoberto aprovado", "cadastro", row.ID, "erro", serr.Error())
				return "", decisionErr(http.StatusInternalServerError, "device %s cadastrado no Palantir (cadastro #%d), mas a credencial não foi gravada (%v); grave-a em Cadastro", p.ObjectKey, row.ID, serr)
			}
		} else {
			extra = []portalsrc.Device{dev}
		}
	}
	// O ciclo recebe a escolha direto; ela só vai para import_overrides
	// depois de o device ser criado, para uma aprovação que não chegou ao
	// fim não ser aplicada depois por outro ciclo sem o journal.
	r, err := d.cycle(ctx, p.ObjectKey, map[string]importer.Override{key: ov}, extra, d.mode)
	if registered != nil && (r == nil || r.applied.Created[model.RefKey(model.KindDevice, cmp.Or(r.res.Devices[p.ObjectKey], p.ObjectKey))] == 0) {
		// Já é do cadastro: o próximo ciclo cria o device no NetBox.
		d.closeApproved(ctx, p.ObjectKey, user)
		why := "veja as pendências do device"
		if r != nil {
			why = cmp.Or(unresolvedFor(r.res, p.ObjectKey), why)
		}
		if errors.Is(err, errCycleBusy) {
			why = "outro ciclo em andamento"
		}
		return withWarnings(fmt.Sprintf("device %s cadastrado no Palantir (cadastro #%d); o NetBox o cria no próximo ciclo (%s)", p.ObjectKey, registered.ID, why), err), nil
	}
	if errors.Is(err, errCycleBusy) {
		return "", decisionErr(http.StatusConflict, "outro ciclo de importação ou reconcile em andamento; tente de novo em instantes")
	}
	if r == nil {
		return "", fmt.Errorf("aprovar %s: %w", p.ObjectKey, err)
	}
	name := r.res.Devices[p.ObjectKey]
	if name == "" {
		name = p.ObjectKey
	}
	chosen := changesFor(r.res.Plan.Changes, name)
	planned := name != "" && slices.ContainsFunc(r.res.Plan.Changes, func(c model.Change) bool {
		return c.Kind == model.KindDevice && c.Key == name && c.Op == model.OpCreate
	})
	if d.mode != model.Apply {
		if !planned {
			return "", d.notCreated(ctx, id, p.ObjectKey, r.res)
		}
		return withWarnings(fmt.Sprintf("dry-run (modes.approve_pending): o device %s seria criado com site %s e role %s; nada foi gravado",
			name, chosen[model.FieldSite], chosen[model.FieldRole]), err), nil
	}
	devID := r.applied.Created[model.RefKey(model.KindDevice, name)]
	if devID == 0 {
		if derr := d.decidedMeanwhile(ctx, id); derr != nil {
			return "", derr
		}
		if !planned {
			return "", d.notCreated(ctx, id, p.ObjectKey, r.res)
		}
		return "", fmt.Errorf("o device %s não foi criado no NetBox: %w", name, errors.Join(err, errors.New("veja a execução no portal")))
	}
	if oerr := d.db.UpsertImportOverride(ctx, store.UpsertImportOverrideParams{Device: key, Site: nonEmpty(site), Role: nonEmpty(role), DecidedBy: user}); oerr != nil {
		d.log.WarnContext(ctx, "registrar a aprovação em import_overrides", "device", name, "erro", oerr.Error())
	}
	msg := fmt.Sprintf("Aprovado por %s no Palantir (pendência #%d): site %s, role %s.", user, id, chosen[model.FieldSite], chosen[model.FieldRole])
	jerr := d.journal(ctx, devID, msg, d.mode)
	if jerr != nil {
		d.log.WarnContext(ctx, "journal da aprovação no netbox", "device", name, "erro", jerr.Error())
	}
	d.closeApproved(ctx, p.ObjectKey, user)
	d.log.InfoContext(ctx, "pendência aprovada e device criado", "usuario", user, "pendencia", id, "device", name, "netbox_id", devID)
	out := fmt.Sprintf("device %s criado no NetBox (id %d) com site %s e role %s", name, devID, chosen[model.FieldSite], chosen[model.FieldRole])
	if jerr != nil {
		out += "; o registro no journal falhou (veja o log)"
	}
	return withWarnings(out, err), nil
}

// Origens de um cadastro (portal_devices.origin, ADR 0010).
const (
	originPortal     = "portal"
	originNetBox     = "netbox"
	originDiscovered = "descoberto"
)

// discoveredDevice monta o cadastro de um device descoberto a partir do
// detalhe da pendência (IP, platform e modelo vistos pelas ferramentas).
func discoveredDevice(p store.PendingItem, site, role, user string) (portalsrc.Device, error) {
	var attrs map[string]string
	if err := json.Unmarshal(p.ObservedValue, &attrs); err != nil {
		return portalsrc.Device{}, fmt.Errorf("detalhe da pendência #%d: %w", p.ID, err)
	}
	ip, err := netip.ParseAddr(attrs["ip"])
	if err != nil {
		return portalsrc.Device{}, decisionErr(http.StatusConflict, "o device %s não tem IP de gerência nas ferramentas; cadastre-o pelo formulário", p.ObjectKey)
	}
	return portalsrc.Device{IP: ip, Name: p.ObjectKey, Platform: attrs["platform"], Model: attrs["modelo"], Site: site, Role: role, By: user}, nil
}

// notCreated explica por que o device não foi (nem seria) criado.
func (d *decisions) notCreated(ctx context.Context, id int64, device string, res *importer.Result) error {
	if derr := d.decidedMeanwhile(ctx, id); derr != nil {
		return derr
	}
	why := unresolvedFor(res, device)
	if why == "" {
		why = "o device já existe no NetBox ou não foi lido pelas fontes"
	}
	return decisionErr(http.StatusConflict, "o device %s ainda não pode ser criado: %s", device, why)
}

// decidedMeanwhile: 409 se a pendência deixou de estar aberta enquanto o
// ciclo esperava a trava (outra aprovação chegou antes).
func (d *decisions) decidedMeanwhile(ctx context.Context, id int64) error {
	if p, err := d.db.GetPendingItem(ctx, id); err == nil && p.Status != "open" {
		return decisionErr(http.StatusConflict, "a pendência #%d já foi decidida (%s) por %s", id, p.Status, deref(p.DecidedBy))
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return "outro usuário"
	}
	return *s
}

// withWarnings acrescenta à mensagem o que falhou no ciclo sem impedir a
// aprovação (uma fonte fora, uma mudança de outro objeto não gravada).
func withWarnings(msg string, err error) string {
	if err == nil {
		return msg
	}
	return msg + "; avisos do ciclo: " + err.Error()
}

// closeApproved fecha as pendências de site e role do device: a aprovação
// resolveu as duas.
func (d *decisions) closeApproved(ctx context.Context, object, user string) {
	items, err := d.db.PendingItemsByObject(ctx, []string{object})
	if err != nil {
		d.log.WarnContext(ctx, "fechar pendências aprovadas", "objeto", object, "erro", err.Error())
		return
	}
	for _, it := range items {
		if !slices.Contains(approvable, it.Kind) || (it.Status != "open" && it.Status != "approved") {
			continue
		}
		if _, err := d.db.MarkPendingApplied(ctx, store.MarkPendingAppliedParams{ID: it.ID, DecidedBy: user}); err != nil {
			d.log.WarnContext(ctx, "fechar pendência aprovada", "pendencia", it.ID, "erro", err.Error())
		}
	}
}

// changesFor devolve o valor planejado de cada campo do device.
func changesFor(changes []model.Change, device string) map[string]string {
	out := map[string]string{}
	for _, c := range changes {
		if c.Kind == model.KindDevice && c.Key == device {
			out[c.Field] = c.To
		}
	}
	return out
}

// unresolvedFor junta o que ainda impede o device de ser criado.
func unresolvedFor(res *importer.Result, device string) string {
	var why []string
	for _, u := range res.Unresolved {
		if u.Key == device {
			why = append(why, u.Detail)
		}
	}
	return strings.Join(why, "; ")
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// newDecisions monta as decisões do serve.
func newDecisions(cfgMode func() model.Mode, db pgImportStore, nb *netbox.Store, run func(ctx context.Context, device string, ov map[string]importer.Override, extra []portalsrc.Device, mode model.Mode) (*cycleResult, error),
	enqueue func(ctx context.Context, netboxID int) (bool, error), creds deviceCreds, log *slog.Logger) *decisions {
	return &decisions{
		creds: creds,
		db:    db, mode: cfgMode(), modeFn: cfgMode, log: log.With("component", "decisoes"),
		catalog: nb.SitesAndRoles,
		cycle:   run,
		journal: func(ctx context.Context, id int, msg string, mode model.Mode) error {
			return nb.Journal(ctx, id, netbox.JournalInfo, msg, mode)
		},
		enqueueProvision: enqueue,
	}
}
