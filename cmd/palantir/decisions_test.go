package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

type fakeDecisionDB struct {
	items      map[int64]*store.PendingItem
	overrides  []store.UpsertImportOverrideParams
	registered []store.CreateRegistryDeviceParams
}

func (f *fakeDecisionDB) CreateRegistryDevice(_ context.Context, a store.CreateRegistryDeviceParams) (store.PortalDevice, error) {
	f.registered = append(f.registered, a)
	return store.PortalDevice{ID: int64(len(f.registered)), MgmtIp: a.MgmtIp, Name: a.Name, Origin: a.Origin}, nil
}

func (f *fakeDecisionDB) GetPendingItem(_ context.Context, id int64) (store.PendingItem, error) {
	if p, ok := f.items[id]; ok {
		return *p, nil
	}
	return store.PendingItem{}, pgx.ErrNoRows
}

func (f *fakeDecisionDB) PendingItemsByObject(_ context.Context, keys []string) ([]store.PendingItem, error) {
	var out []store.PendingItem
	for _, p := range f.items {
		for _, k := range keys {
			if p.ObjectKey == k {
				out = append(out, *p)
			}
		}
	}
	return out, nil
}

func (f *fakeDecisionDB) set(id int64, from []string, to, by string) int64 {
	p, ok := f.items[id]
	if !ok {
		return 0
	}
	for _, s := range from {
		if p.Status == s {
			p.Status, p.DecidedBy = to, &by
			return 1
		}
	}
	return 0
}

func (f *fakeDecisionDB) SetPendingException(_ context.Context, a store.SetPendingExceptionParams) (int64, error) {
	return f.set(a.ID, []string{"open"}, "exception", a.DecidedBy), nil
}

func (f *fakeDecisionDB) ReopenPendingItem(_ context.Context, a store.ReopenPendingItemParams) (int64, error) {
	return f.set(a.ID, []string{"exception"}, "open", a.DecidedBy), nil
}

func (f *fakeDecisionDB) MarkPendingApplied(_ context.Context, a store.MarkPendingAppliedParams) (int64, error) {
	return f.set(a.ID, []string{"open", "approved"}, "applied", a.DecidedBy), nil
}

func (f *fakeDecisionDB) UpsertImportOverride(_ context.Context, a store.UpsertImportOverrideParams) error {
	f.overrides = append(f.overrides, a)
	return nil
}

type decisionEnv struct {
	d        *decisions
	db       *fakeDecisionDB
	cycles   []map[string]importer.Override
	journals []string
	logs     *bytes.Buffer
	enqueued []int
	creds    *fakeCreds
	created  bool // o ciclo cria o device
	// busy: outro ciclo com a trava; ipIssue: o device tem também um IP
	// de gerência sem interface (não impede a criação); before roda antes
	// do ciclo (outra aprovação no meio).
	busy    bool
	ipIssue bool
	before  func()
	// extra: cadastros passados ao ciclo (aprovação de descoberto em dry-run).
	extra []portalsrc.Device
}

func newDecisionEnv(t *testing.T, mode model.Mode) *decisionEnv {
	t.Helper()
	e := &decisionEnv{logs: &bytes.Buffer{}, created: true, db: &fakeDecisionDB{items: map[int64]*store.PendingItem{
		1: {ID: 1, Kind: importer.UnresolvedNoSite, ObjectKey: "SW-NOVO-01", Status: "open"},
		2: {ID: 2, Kind: importer.UnresolvedNoRole, ObjectKey: "SW-NOVO-01", Status: "open"},
		3: {ID: 3, Kind: importer.UnresolvedDuplicate, ObjectKey: "SW-DUP-01", Status: "open"},
		4: {ID: 4, Kind: provision.PendingFailed, ObjectKey: "netbox-device:42", Status: "open"},
		5: {ID: 5, Kind: provision.PendingRemoveFailed, ObjectKey: "netbox-device:43", Status: "open"},
	}}}
	e.creds = &fakeCreds{kinds: map[int64]map[string]string{}}
	e.d = &decisions{
		creds: e.creds,
		db:    e.db, mode: mode, log: slog.New(slog.NewJSONHandler(e.logs, nil)),
		catalog: func(context.Context) ([]model.CatalogItem, []model.CatalogItem, error) {
			return []model.CatalogItem{{Slug: "pop-centro", Name: "POP-CENTRO"}}, []model.CatalogItem{{Slug: "switch", Name: "Switch"}}, nil
		},
		cycle: func(_ context.Context, device string, ov map[string]importer.Override, extra []portalsrc.Device, m model.Mode) (*cycleResult, error) {
			e.extra = append(e.extra, extra...)
			if e.before != nil {
				e.before()
			}
			if e.busy {
				return nil, errCycleBusy
			}
			e.cycles = append(e.cycles, ov)
			o := ov["SW-NOVO-01"]
			res := &importer.Result{Devices: map[string]string{device: device}}
			if o.Site == "" || o.Role == "" {
				res.Unresolved = []importer.Unresolved{{Kind: importer.UnresolvedNoRole, Key: device, Detail: "nenhuma regra de import.roles casa"}}
				return &cycleResult{mode: m, res: res}, nil
			}
			res.Plan.Changes = []model.Change{{Kind: model.KindDevice, Op: model.OpCreate, Key: device, Field: model.FieldSite, To: o.Site},
				{Kind: model.KindDevice, Op: model.OpCreate, Key: device, Field: model.FieldRole, To: o.Role}}
			if e.ipIssue {
				res.Unresolved = []importer.Unresolved{{Kind: importer.UnresolvedMgmtIP, Key: device, Detail: "IP de gerência sem interface"}}
			}
			r := &cycleResult{mode: m, res: res}
			if m == model.Apply && e.created {
				r.applied.Created = map[string]int{model.RefKey(model.KindDevice, device): 900}
			}
			return r, nil
		},
		journal: func(_ context.Context, _ int, msg string, m model.Mode) error {
			if m != model.Apply {
				t.Errorf("journal chamado em %s (R2)", m)
				return errors.New("dry-run")
			}
			e.journals = append(e.journals, msg)
			return nil
		},
		enqueueProvision: func(_ context.Context, id int) (bool, error) {
			e.enqueued = append(e.enqueued, id)
			return true, nil
		},
	}
	return e
}

func status(t *testing.T, err error) int {
	t.Helper()
	var de *portal.DecisionError
	require.ErrorAs(t, err, &de)
	return de.Status
}

func TestAprovarCriaODeviceComJournalEFechaAsPendencias(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	msg, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	require.NoError(t, err)
	assert.Contains(t, msg, "criado no NetBox (id 900)")
	require.Len(t, e.journals, 1)
	assert.Contains(t, e.journals[0], "Aprovado por chefe no Palantir (pendência #1): site pop-centro, role switch.")
	require.Len(t, e.db.overrides, 1, "a escolha fica guardada")
	assert.Equal(t, "SW-NOVO-01", e.db.overrides[0].Device)
	assert.Equal(t, "applied", e.db.items[1].Status)
	assert.Equal(t, "applied", e.db.items[2].Status, "a pendência de role do mesmo device também")
	assert.Contains(t, e.logs.String(), `"usuario":"chefe"`)
}

func TestR2_AprovacaoEmDryRunNaoGravaNoNetBox(t *testing.T) {
	e := newDecisionEnv(t, model.DryRun)
	msg, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	require.NoError(t, err)
	assert.Contains(t, msg, "dry-run")
	assert.Contains(t, msg, "seria criado com site pop-centro e role switch")
	assert.Empty(t, e.journals)
	assert.Empty(t, e.db.overrides, "nada gravado nem no banco")
	assert.Equal(t, "open", e.db.items[1].Status)
	require.Len(t, e.cycles, 1)
	assert.Equal(t, importer.Override{Site: "pop-centro", Role: "switch", By: "chefe"}, e.cycles[0]["SW-NOVO-01"], "o ciclo usa a escolha")
}

func TestR3_AprovarDeNovoNaoDuplica(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	_, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	require.NoError(t, err)
	_, err = e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	assert.Equal(t, http.StatusConflict, status(t, err))
	assert.Len(t, e.cycles, 1, "o segundo pedido não roda outro ciclo")
	assert.Len(t, e.journals, 1)
}

func TestAprovarRecusaOQueNaoSeAplica(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	_, err := e.d.Approve(t.Context(), 99, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	assert.Equal(t, http.StatusNotFound, status(t, err))
	_, err = e.d.Approve(t.Context(), 3, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	assert.Equal(t, http.StatusConflict, status(t, err), "duplicado só tem exceção")
	_, err = e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "", Role: "switch"})
	assert.Equal(t, http.StatusBadRequest, status(t, err), "sem site")
	_, err = e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-fantasma", Role: "switch"})
	assert.Equal(t, http.StatusBadRequest, status(t, err), "site fora do NetBox")
	assert.Empty(t, e.cycles)

	// Escolheu o site, mas o device também não tem role: não cria.
	_, err = e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: ""})
	assert.Equal(t, http.StatusConflict, status(t, err))
	assert.Empty(t, e.journals)
	assert.Equal(t, "open", e.db.items[1].Status)
}

func TestR4_AprovacaoNaoApaga(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	var planned []model.Change
	inner := e.d.cycle
	e.d.cycle = func(ctx context.Context, device string, ov map[string]importer.Override, extra []portalsrc.Device, m model.Mode) (*cycleResult, error) {
		r, err := inner(ctx, device, ov, extra, m)
		planned = append(planned, r.res.Plan.Changes...)
		return r, err
	}
	_, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	require.NoError(t, err)
	// O plano só cria e atualiza (o modelo nem tem exclusão), e a
	// aprovação não pede remoção a nenhuma ferramenta.
	require.NotEmpty(t, planned)
	for _, c := range planned {
		assert.Contains(t, []model.Op{model.OpCreate, model.OpUpdate}, c.Op)
	}
	assert.Empty(t, e.enqueued)
}

func TestExcecaoEReabrir(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	_, err := e.d.Exception(t.Context(), 3, "chefe")
	require.NoError(t, err)
	assert.Equal(t, "exception", e.db.items[3].Status)
	_, err = e.d.Exception(t.Context(), 3, "chefe")
	assert.Equal(t, http.StatusConflict, status(t, err))
	_, err = e.d.Approve(t.Context(), 3, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	assert.Equal(t, http.StatusConflict, status(t, err))
	_, err = e.d.Reopen(t.Context(), 3, "chefe")
	require.NoError(t, err)
	assert.Equal(t, "open", e.db.items[3].Status)
	_, err = e.d.Reopen(t.Context(), 3, "chefe")
	assert.Equal(t, http.StatusConflict, status(t, err))
}

func TestTentarDeNovoSoParaProvisionamentoQueFalhou(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	msg, err := e.d.Retry(t.Context(), 4, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "device 42 na fila")
	assert.Equal(t, []int{42}, e.enqueued)
	_, err = e.d.Retry(t.Context(), 5, "chefe")
	assert.Equal(t, http.StatusConflict, status(t, err), "a remoção se repete sozinha")
	_, err = e.d.Retry(t.Context(), 1, "chefe")
	assert.Equal(t, http.StatusConflict, status(t, err))
}

func TestR10_JournalELogSemSegredo(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	_, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	require.NoError(t, err)
	// O journal e o log levam só usuário, pendência, site e role.
	for _, s := range append(e.journals, e.logs.String()) {
		for _, sensitive := range []string{"token", "senha", "password", "community", "Authorization"} {
			assert.NotContains(t, s, sensitive)
		}
	}
}

func TestAprovarComPendenciaQueNaoImpedeACriacao(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	e.ipIssue = true
	msg, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	require.NoError(t, err)
	assert.Contains(t, msg, "criado no NetBox (id 900)")
	assert.Len(t, e.journals, 1)
	assert.Equal(t, "applied", e.db.items[1].Status)
}

func TestAprovacaoQueNaoChegaAoFimNaoGuardaAEscolha(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	e.busy = true
	_, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	assert.Equal(t, http.StatusConflict, status(t, err))
	e.busy = false
	_, err = e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: ""})
	assert.Equal(t, http.StatusConflict, status(t, err), "falta a role")
	assert.Empty(t, e.db.overrides, "nada fica para outro ciclo aplicar sem o journal")
	assert.Equal(t, "open", e.db.items[1].Status)
}

func TestAprovacaoConcorrenteResponde409(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	// Enquanto esperava a trava, outra aprovação criou o device.
	e.created = false
	e.before = func() { e.db.set(1, []string{"open"}, "applied", "outro") }
	_, err := e.d.Approve(t.Context(), 1, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	assert.Equal(t, http.StatusConflict, status(t, err))
	var de *portal.DecisionError
	require.ErrorAs(t, err, &de)
	assert.Contains(t, de.Msg, "já foi decidida (applied) por outro")
	assert.Empty(t, e.journals)
}

// descoberto é a escolha da aprovação do descoberto, com a credencial SNMP.
func descoberto(site, role string) portal.Approval {
	return portal.Approval{Site: site, Role: role, Creds: portal.Credentials{SNMP: snmpBlock()}}
}

func discoveredItem(e *decisionEnv) {
	e.db.items[10] = &store.PendingItem{ID: 10, Kind: importer.UnresolvedDiscovered, ObjectKey: "SW-NOVO-01", Status: "open",
		ObservedValue: []byte(`{"detalhe":"visto por librenms","ip":"192.0.2.50","platform":"huawei-vrp","modelo":"S5735"}`)}
}

func TestAprovarDescobertoCadastraNoPalantirENoNetBox(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	e.created = true
	discoveredItem(e)
	msg, err := e.d.Approve(t.Context(), 10, "chefe", descoberto("pop-centro", "switch"))
	require.NoError(t, err)
	assert.Contains(t, msg, "criado no NetBox (id 900)")
	require.Len(t, e.db.registered, 1, "vira device legítimo do cadastro (R0)")
	reg := e.db.registered[0]
	assert.Equal(t, "192.0.2.50", reg.MgmtIp.String())
	assert.Equal(t, originDiscovered, reg.Origin)
	assert.Equal(t, "huawei-vrp", *reg.Platform)
	assert.True(t, reg.Monitored)
	assert.Empty(t, e.extra, "em apply o ciclo lê o cadastro do banco")
	assert.Equal(t, "applied", e.db.items[10].Status)
	require.Len(t, e.creds.saved, 1, "a credencial SNMP vai junto com o cadastro (R7)")
	assert.Equal(t, "v2c", e.creds.saved[0].SNMP.Version)
}

func TestR7_AprovarDescobertoExigeCredencialSNMP(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	e.created = true
	discoveredItem(e)
	_, err := e.d.Approve(t.Context(), 10, "chefe", portal.Approval{Site: "pop-centro", Role: "switch"})
	var de *portal.DecisionError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, http.StatusBadRequest, de.Status)
	assert.Contains(t, de.Msg, "R7")
	assert.Empty(t, e.db.registered)
	assert.Empty(t, e.cycles)
	assert.Equal(t, "open", e.db.items[10].Status)
}

func TestAprovarDescobertoSemCriarNoNetBoxFicaNoCadastro(t *testing.T) {
	e := newDecisionEnv(t, model.Apply)
	discoveredItem(e)
	// Sem role: o ciclo não cria; o cadastro fica e o próximo ciclo tenta.
	msg, err := e.d.Approve(t.Context(), 10, "chefe", descoberto("pop-centro", ""))
	require.NoError(t, err)
	assert.Contains(t, msg, "cadastrado no Palantir (cadastro #1)")
	assert.Contains(t, msg, "nenhuma regra de import.roles casa")
	require.Len(t, e.db.registered, 1)
	assert.Equal(t, "applied", e.db.items[10].Status)
}

func TestR2_AprovarDescobertoEmDryRunNaoCadastra(t *testing.T) {
	e := newDecisionEnv(t, model.DryRun)
	discoveredItem(e)
	msg, err := e.d.Approve(t.Context(), 10, "chefe", descoberto("pop-centro", "switch"))
	require.NoError(t, err)
	assert.Contains(t, msg, "dry-run")
	assert.Empty(t, e.db.registered, "dry-run não grava o cadastro")
	require.Len(t, e.extra, 1, "o ciclo recebe o cadastro só em memória")
	assert.Equal(t, "192.0.2.50", e.extra[0].IP.String())
	assert.Equal(t, "open", e.db.items[10].Status)
	assert.Empty(t, e.creds.saved, "dry-run não grava credencial")
}
