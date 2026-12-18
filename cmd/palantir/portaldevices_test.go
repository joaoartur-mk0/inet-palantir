package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// fakeRegistryDB guarda os cadastros em memória; nunca apaga linha.
type fakeRegistryDB struct {
	rows   []store.PortalDevice
	nextID int64
}

func (f *fakeRegistryDB) ListPortalDevices(context.Context) ([]store.PortalDevice, error) {
	return append([]store.PortalDevice(nil), f.rows...), nil
}

func (f *fakeRegistryDB) find(id int64) *store.PortalDevice {
	for i := range f.rows {
		if f.rows[i].ID == id {
			return &f.rows[i]
		}
	}
	return nil
}

func (f *fakeRegistryDB) GetPortalDevice(_ context.Context, id int64) (store.PortalDevice, error) {
	if r := f.find(id); r != nil {
		return *r, nil
	}
	return store.PortalDevice{}, pgx.ErrNoRows
}

func (f *fakeRegistryDB) CreatePortalDevice(_ context.Context, a store.CreatePortalDeviceParams) (store.PortalDevice, error) {
	f.nextID++
	r := store.PortalDevice{ID: f.nextID, MgmtIp: a.MgmtIp, Name: a.Name, Platform: a.Platform, Model: a.Model, Site: a.Site,
		Role: a.Role, Description: a.Description, Monitored: a.Monitored, CreatedBy: a.UserName, UpdatedBy: a.UserName}
	f.rows = append(f.rows, r)
	return r, nil
}

func (f *fakeRegistryDB) UpdatePortalDevice(_ context.Context, a store.UpdatePortalDeviceParams) (store.PortalDevice, error) {
	r := f.find(a.ID)
	if r == nil || r.RetiredAt.Valid {
		return store.PortalDevice{}, pgx.ErrNoRows
	}
	r.MgmtIp, r.Name, r.Platform, r.Model, r.Site, r.Role = a.MgmtIp, a.Name, a.Platform, a.Model, a.Site, a.Role
	r.Description, r.UpdatedBy, r.Monitored = a.Description, a.UserName, a.Monitored
	if r.NetboxID != nil && !r.OwnedAt.Valid {
		r.OwnedAt = pgtype.Timestamptz{Valid: true}
	}
	return *r, nil
}

func (f *fakeRegistryDB) SetPortalDeviceNetBoxID(_ context.Context, a store.SetPortalDeviceNetBoxIDParams) error {
	if r := f.find(a.ID); r != nil {
		r.NetboxID = a.NetboxID
	}
	return nil
}

func (f *fakeRegistryDB) RetirePortalDevice(_ context.Context, a store.RetirePortalDeviceParams) (store.PortalDevice, error) {
	r := f.find(a.ID)
	if r == nil || r.RetiredAt.Valid {
		return store.PortalDevice{}, pgx.ErrNoRows
	}
	r.RetiredBy, r.RetiredAt = a.UserName, pgtype.Timestamptz{Valid: true}
	return *r, nil
}

// fakeCreds guarda as credenciais por device em memória; nunca devolve
// segredo ao portal, como o confstore.
type fakeCreds struct {
	kinds map[int64]map[string]string // id → tipo → usuário
	saved []config.CredentialProfile
}

func (f *fakeCreds) Save(_ context.Context, id int64, p config.CredentialProfile, _ string) error {
	if f.kinds[id] == nil {
		f.kinds[id] = map[string]string{}
	}
	if p.SNMP != nil {
		f.kinds[id][confstore.CredSNMP] = ""
	}
	if p.SSH != nil {
		f.kinds[id][confstore.CredSSH] = p.SSH.User
	}
	if p.Telnet != nil {
		f.kinds[id][confstore.CredTelnet] = p.Telnet.User
	}
	if p.RouterOS != nil {
		f.kinds[id][confstore.CredRouterOS] = p.RouterOS.User
	}
	f.saved = append(f.saved, p)
	return nil
}

func (f *fakeCreds) Remove(_ context.Context, id int64, kind, _ string) error {
	delete(f.kinds[id], kind)
	return nil
}

func (f *fakeCreds) Summary(_ context.Context, id int64) ([]confstore.CredentialSummary, error) {
	var out []confstore.CredentialSummary
	for _, k := range confstore.CredentialKinds {
		if u, ok := f.kinds[id][k]; ok {
			out = append(out, confstore.CredentialSummary{Kind: k, Username: u})
		}
	}
	return out, nil
}

type registryEnv struct {
	g        *registry
	db       *fakeRegistryDB
	creds    *fakeCreds
	enqueued []int
	cycles   [][]portalsrc.Device // extra de cada ciclo
	applied  []model.Plan
	journals []string
	nbIPs    map[netip.Addr]int // IPs que já estão em devices do NetBox
	nbDevs   map[int]*model.Device
	nbNames  map[string]int // nomes que já estão no NetBox
	linked   int            // device existente que o ciclo vincula (0: nenhum)
	created  bool           // o ciclo cria o device
	logs     *bytes.Buffer
}

func newRegistryEnv(t *testing.T, mode model.Mode) *registryEnv {
	t.Helper()
	e := &registryEnv{db: &fakeRegistryDB{}, creds: &fakeCreds{kinds: map[int64]map[string]string{}}, nbIPs: map[netip.Addr]int{}, nbDevs: map[int]*model.Device{}, nbNames: map[string]int{}, created: true, logs: &bytes.Buffer{}}
	e.g = &registry{
		db: e.db, mode: mode, log: slog.New(slog.NewJSONHandler(e.logs, nil)),
		creds: e.creds,
		enqueue: func(_ context.Context, id int) (bool, error) {
			e.enqueued = append(e.enqueued, id)
			return true, nil
		},
		catalog: func(context.Context) (model.Catalog, error) {
			return model.Catalog{
				Sites:       []model.CatalogItem{{ID: 1, Slug: "pop-centro", Name: "POP-CENTRO"}, {ID: 2, Slug: "pop-norte", Name: "POP-NORTE"}},
				Roles:       []model.CatalogItem{{ID: 5, Slug: "switch", Name: "Switch"}, {ID: 6, Slug: "router", Name: "Router"}},
				Platforms:   []model.CatalogItem{{ID: 3, Slug: "huawei-vrp"}, {ID: 4, Slug: "routeros-v7"}},
				DeviceTypes: []model.CatalogItem{{ID: 8, Slug: "s5735", Name: "S5735"}},
				Tags:        []model.CatalogItem{{ID: 9, Slug: model.TagMonitor}},
			}, nil
		},
		existing: func(_ context.Context, ip netip.Addr) ([]int, error) {
			if id, ok := e.nbIPs[ip]; ok {
				return []int{id}, nil
			}
			return nil, nil
		},
		named: func(_ context.Context, name string) ([]int, error) {
			if id, ok := e.nbNames[name]; ok {
				return []int{id}, nil
			}
			return nil, nil
		},
		device: func(_ context.Context, id int) (*model.Device, error) { return e.nbDevs[id], nil },
		cycle: func(_ context.Context, ip string, extra []portalsrc.Device, m model.Mode) (*cycleResult, error) {
			e.cycles = append(e.cycles, extra)
			addr := netip.MustParseAddr(ip)
			// O ciclo vê o cadastro do banco ou o extra, como portalDevices.
			var devs []portalsrc.Device
			for _, r := range e.db.rows {
				if r.NetboxID == nil && !r.RetiredAt.Valid && r.MgmtIp == addr {
					devs = append(devs, portalDevice(r))
				}
			}
			devs = append(devs, extra...)
			res := &importer.Result{Devices: map[string]string{}}
			r := &cycleResult{mode: m, res: res, view: &model.View{}, nb: &model.Intended{}}
			if len(devs) == 0 {
				return r, nil
			}
			d := devs[0]
			name := d.Name
			if name == "" {
				name = portalsrc.DefaultName(d.IP)
			}
			r.view.Devices = []model.Device{{Name: name, MgmtIP: d.IP}}
			res.Devices[name] = name
			// O ciclo liga o cadastro ao device (linkPortalDevices).
			link := func(id int) {
				for i := range e.db.rows {
					if e.db.rows[i].MgmtIp == d.IP && e.db.rows[i].NetboxID == nil && m == model.Apply {
						e.db.rows[i].NetboxID = new(int32(id)) // #nosec G115 -- ids pequenos do teste
					}
				}
			}
			if e.linked > 0 {
				link(e.linked)
				return r, nil
			}
			if !e.created {
				res.Unresolved = []importer.Unresolved{{Kind: importer.UnresolvedNoRole, Key: name, Detail: "nenhuma regra de import.roles casa"}}
				return r, nil
			}
			site, role := d.Site, d.Role
			if site == "" {
				site = "pop-centro"
			}
			if role == "" {
				role = "switch"
			}
			res.Plan.Changes = []model.Change{
				{Kind: model.KindDevice, Op: model.OpCreate, Key: name, Field: model.FieldSite, To: site},
				{Kind: model.KindDevice, Op: model.OpCreate, Key: name, Field: model.FieldRole, To: role},
			}
			if m == model.Apply {
				r.applied.Created = map[string]int{model.RefKey(model.KindDevice, name): 77}
				link(77)
			}
			return r, nil
		},
		apply: func(_ context.Context, plan model.Plan, m model.Mode) (model.ApplyResult, error) {
			if m != model.Apply {
				t.Fatalf("apply chamado em %s (R2)", m)
			}
			e.applied = append(e.applied, plan)
			return model.ApplyResult{Mode: m, Applied: plan.Changes}, nil
		},
		journal: func(_ context.Context, _ int, msg string, m model.Mode) error {
			if m != model.Apply {
				t.Fatalf("journal chamado em %s (R2)", m)
			}
			e.journals = append(e.journals, msg)
			return nil
		},
	}
	return e
}

func statusOf(t *testing.T, err error) int {
	t.Helper()
	var de *portal.DecisionError
	require.ErrorAs(t, err, &de)
	return de.Status
}

// snmpBlock é a credencial SNMP do formulário (valor de teste, R10).
func snmpBlock() *portal.BlockInput {
	return &portal.BlockInput{Option: "v2c", Secret: "comunidade-de-teste"}
}

var novoSW = portal.DeviceInput{IP: "192.0.2.77", Platform: "huawei-vrp", Site: "pop-centro", Role: "switch", Monitored: true,
	Creds: portal.Credentials{SNMP: snmpBlock()}}

func TestR2_CadastroPeloPortalEmDryRunNaoGrava(t *testing.T) {
	e := newRegistryEnv(t, model.DryRun)
	msg, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "dry-run")
	assert.Contains(t, msg, "DEV-192-0-2-77")
	assert.Contains(t, msg, "nada foi gravado")
	assert.Empty(t, e.db.rows, "dry-run não grava o cadastro no banco")
	require.Len(t, e.cycles, 1)
	require.Len(t, e.cycles[0], 1, "o ciclo recebe o cadastro em memória")
	assert.Contains(t, msg, "credenciais snmp")
	assert.Empty(t, e.creds.saved, "dry-run não grava credencial")
	assert.Empty(t, e.journals)

	// Alterar e retirar em dry-run também não gravam nada.
	e.db.rows = []store.PortalDevice{{ID: 1, MgmtIp: netip.MustParseAddr("192.0.2.78"), Platform: new("huawei-vrp"),
		NetboxID: new(int32(9)), Monitored: true}}
	e.nbDevs[9] = &model.Device{Name: "SW-X", Status: "active", Platform: "huawei-vrp", Tags: []string{model.TagMonitor}}
	msg, err = e.g.Update(t.Context(), 1, portal.DeviceInput{IP: "192.0.2.78", Name: "SW-Y", Platform: "huawei-vrp", Monitored: true,
		Creds: portal.Credentials{SNMP: snmpBlock()}}, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "dry-run")
	assert.Contains(t, msg, model.FieldName)
	assert.Empty(t, str(e.db.rows[0].Name))
	assert.Empty(t, e.creds.saved)
	assert.Empty(t, e.enqueued)
	msg, err = e.g.Retire(t.Context(), 1, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "decommissioning")
	assert.False(t, e.db.rows[0].RetiredAt.Valid)
}

func TestCadastroEmApplyCriaERegistraOID(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	msg, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "criado no NetBox (id 77)")
	require.Len(t, e.db.rows, 1)
	require.NotNil(t, e.db.rows[0].NetboxID)
	assert.EqualValues(t, 77, *e.db.rows[0].NetboxID)
	assert.Equal(t, "chefe", e.db.rows[0].CreatedBy)
	require.Len(t, e.cycles, 1)
	assert.Empty(t, e.cycles[0], "em apply o ciclo lê o cadastro do banco")
	assert.Empty(t, e.journals, "o journal do cadastro é do ciclo (linkPortalDevices)")

	row, err := e.g.Get(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, portal.DeviceStateCreated, row.State)
	require.NotNil(t, row.Stored.SNMP, "a página mostra a credencial guardada")
	require.Len(t, e.creds.saved, 1)
	assert.Equal(t, "v2c", e.creds.saved[0].SNMP.Version)
}

func TestR7_MonitorarExigeCredencialSNMP(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	in := novoSW
	in.Creds = portal.Credentials{}
	_, err := e.g.Create(t.Context(), in, "chefe")
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
	assert.Contains(t, err.Error(), "R7")
	assert.Empty(t, e.db.rows)

	// Sem Monitorar, credencial é opcional.
	in.Monitored = false
	_, err = e.g.Create(t.Context(), in, "chefe")
	require.NoError(t, err)
	assert.Empty(t, e.creds.saved)
}

func TestR10_CredencialSemSegredoNaoVolta(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	for name, cr := range map[string]portal.Credentials{
		"snmp sem comunidade": {SNMP: &portal.BlockInput{Option: "v2c"}},
		"snmp v3":             {SNMP: &portal.BlockInput{Option: "v3", Secret: "x"}},
		"ssh sem usuário":     {SNMP: snmpBlock(), SSH: &portal.BlockInput{Secret: "x"}},
		"ssh sem senha":       {SNMP: snmpBlock(), SSH: &portal.BlockInput{User: "leitura"}},
		"routeros transporte": {SNMP: snmpBlock(), RouterOS: &portal.BlockInput{User: "leitura", Option: "telnet", Secret: "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			in := novoSW
			in.Creds = cr
			_, err := e.g.Create(t.Context(), in, "chefe")
			assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
			assert.NotContains(t, err.Error(), "comunidade-de-teste")
		})
	}
	assert.Empty(t, e.db.rows)
	assert.Empty(t, e.creds.saved)
}

func TestEdicaoMantemSegredoETiraTipoDesmarcado(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	e.creds.kinds[1] = map[string]string{confstore.CredSNMP: "", confstore.CredSSH: "leitura"}
	in := portal.DeviceInput{IP: "192.0.2.77", Site: "pop-centro", Role: "switch", Platform: "huawei-vrp", Monitored: true,
		Creds: portal.Credentials{SNMP: &portal.BlockInput{Option: "v2c"}}} // comunidade em branco: mantém
	msg, err := e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "credenciais gravadas (snmp)")
	assert.Equal(t, map[string]string{confstore.CredSNMP: ""}, e.creds.kinds[1], "o SSH desmarcado sai do device")
	require.Len(t, e.creds.saved, 1)
	assert.True(t, e.creds.saved[0].SNMP.Community.IsZero(), "segredo em branco: o Save mantém o guardado")
	assert.Equal(t, []int{77}, e.enqueued, "a credencial nova vai ao LibreNMS")
}

func TestR7_CadastroExigePlatform(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	in := novoSW
	in.Platform = ""
	_, err := e.g.Create(t.Context(), in, "chefe")
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
	assert.Contains(t, err.Error(), "R7")
	assert.Empty(t, e.db.rows)
	assert.Empty(t, e.cycles)
}

func TestCadastroSemMonitorar(t *testing.T) {
	e := newRegistryEnv(t, model.DryRun)
	in := novoSW
	in.Monitored = false
	msg, err := e.g.Create(t.Context(), in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "sem monitorar")
	require.Len(t, e.cycles, 1)
	assert.True(t, e.cycles[0][0].Unmonitored, "o ciclo cria o device sem a tag monitorar")

	e = newRegistryEnv(t, model.Apply)
	_, err = e.g.Create(t.Context(), in, "chefe")
	require.NoError(t, err)
	require.Len(t, e.db.rows, 1)
	assert.False(t, e.db.rows[0].Monitored, "a escolha fica no cadastro")
}

func TestCadastroNaoCriadoFicaPendente(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	e.created = false
	msg, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "ainda não foi criado")
	assert.Contains(t, msg, "nenhuma regra de import.roles casa")
	require.Len(t, e.db.rows, 1)
	assert.Nil(t, e.db.rows[0].NetboxID)
	assert.False(t, e.db.rows[0].RetiredAt.Valid, "o próximo ciclo tenta de novo")
}

func TestR3_CadastroRepetidoNaoDuplica(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	e.created = false
	_, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	_, err = e.g.Create(t.Context(), novoSW, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	assert.Len(t, e.db.rows, 1)

	// IP que já está num device do NetBox: nem grava, nem roda o ciclo.
	e.nbIPs[netip.MustParseAddr("192.0.2.80")] = 12
	in := novoSW
	in.IP = "192.0.2.80"
	_, err = e.g.Create(t.Context(), in, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	assert.Len(t, e.db.rows, 1)
	assert.Len(t, e.cycles, 1)
}

func TestCadastroValidaFormulario(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	for name, in := range map[string]portal.DeviceInput{
		"sem IP":            {Platform: "huawei-vrp"},
		"IP inválido":       {IP: "10.0.0.300", Platform: "huawei-vrp"},
		"loopback":          {IP: "127.0.0.1", Platform: "huawei-vrp"},
		"platform estranha": {IP: "192.0.2.1", Platform: "windows"},
		"site inexistente":  {IP: "192.0.2.1", Platform: "huawei-vrp", Site: "lua"},
		"role inexistente":  {IP: "192.0.2.1", Platform: "huawei-vrp", Role: "nave"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.g.Create(t.Context(), in, "chefe")
			assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
		})
	}
	assert.Empty(t, e.db.rows)
	assert.Empty(t, e.cycles)
}

func createdRow(e *registryEnv) {
	e.db.rows = []store.PortalDevice{{ID: 1, MgmtIp: netip.MustParseAddr("192.0.2.77"), Site: new("pop-centro"), Role: new("switch"),
		Platform: new("huawei-vrp"), NetboxID: new(int32(77)), CreatedBy: "chefe", Monitored: true}}
	e.db.nextID = 1
	e.nbDevs[77] = &model.Device{Name: "SW-CENTRO-07", Status: "active", Platform: "huawei-vrp", Site: "POP-CENTRO", Role: "Switch",
		MgmtIP: netip.MustParseAddr("192.0.2.77"), Tags: []string{model.TagMonitor}, IDs: model.ExternalIDs{NetBox: 77}}
	e.creds.kinds[1] = map[string]string{confstore.CredSNMP: ""}
}

// TestR5_EdicaoPeloPortalVaiAoNetBox: num device já criado, todo campo do
// portal muda pelo cadastro e vai na hora ao NetBox, com origem portal e
// journal (ADR 0010).
func TestR5_EdicaoPeloPortalVaiAoNetBox(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	in := portal.DeviceInput{IP: "192.0.2.77", Name: "SW-NORTE-01", Site: "pop-norte", Role: "router", Platform: "routeros-v7",
		Model: "S5735", Description: "rack 2", Monitored: false}
	msg, err := e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "SW-CENTRO-07 alterado no NetBox")
	require.Len(t, e.applied, 1)
	fields := map[string]string{}
	for _, c := range e.applied[0].Changes {
		assert.Equal(t, model.OpUpdate, c.Op)
		assert.Equal(t, 77, c.ObjectID)
		assert.Equal(t, model.OriginPortal, c.Origin, "o writer só aceita campo protegido com origem portal")
		assert.Contains(t, c.Reason, "chefe")
		fields[c.Field] = c.To
	}
	assert.Equal(t, map[string]string{model.FieldName: "SW-NORTE-01", model.FieldSite: "pop-norte", model.FieldRole: "router",
		model.FieldPlatform: "routeros-v7", model.FieldDeviceType: "s5735", model.FieldDescription: "rack 2", model.FieldTags: ""}, fields)
	assert.Equal(t, 4, e.applied[0].Refs[model.RefKey(model.KindPlatform, "routeros-v7")])
	assert.Equal(t, 2, e.applied[0].Refs[model.RefKey(model.FieldSite, "pop-norte")])
	assert.Equal(t, "SW-NORTE-01", str(e.db.rows[0].Name))
	assert.True(t, e.db.rows[0].OwnedAt.Valid, "o baseline do ciclo não desfaz a edição")
	require.Len(t, e.journals, 1)
	assert.Contains(t, e.journals[0], "chefe")
	assert.Empty(t, e.enqueued, "sem monitorar, não vai às ferramentas")
	assert.Contains(t, msg, "sem monitorar")

	// Sem mudança: nada é gravado.
	e.nbDevs[77] = &model.Device{Name: "SW-NORTE-01", Status: "active", Platform: "routeros-v7", Site: "POP-NORTE", Role: "Router",
		Model: "S5735", Description: "rack 2", MgmtIP: netip.MustParseAddr("192.0.2.77"), IDs: model.ExternalIDs{NetBox: 77}}
	e.creds.kinds[1] = nil
	msg, err = e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "nada mudou")
	assert.Len(t, e.applied, 1)
}

func TestEdicaoDoIPFicaParaOCiclo(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	in := portal.DeviceInput{IP: "192.0.2.99", Site: "pop-centro", Role: "switch", Platform: "huawei-vrp", Monitored: true,
		Creds: portal.Credentials{SNMP: &portal.BlockInput{Option: "v2c"}}}
	msg, err := e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "próximo ciclo")
	assert.Equal(t, netip.MustParseAddr("192.0.2.99"), e.db.rows[0].MgmtIp)
	assert.Empty(t, e.applied, "o primário muda no ciclo, que tem os IPs do device")
	assert.Equal(t, []int{77}, e.enqueued)

	// IP ou nome de outro device do NetBox: recusado (R3).
	e.nbIPs[netip.MustParseAddr("192.0.2.100")] = 12
	in.IP = "192.0.2.100"
	_, err = e.g.Update(t.Context(), 1, in, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	in.IP = "192.0.2.99"
	e.nbNames["SW-OUTRO"] = 13
	in.Name = "SW-OUTRO"
	_, err = e.g.Update(t.Context(), 1, in, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	assert.Empty(t, e.applied)
}

func TestEdicaoComValorForaDoNetBoxRecusada(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	in := portal.DeviceInput{IP: "192.0.2.77", Site: "pop-centro", Role: "switch", Platform: "huawei-vrp", Model: "modelo-que-nao-existe",
		Monitored: true, Creds: portal.Credentials{SNMP: &portal.BlockInput{Option: "v2c"}}}
	_, err := e.g.Update(t.Context(), 1, in, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	assert.Contains(t, err.Error(), "modelo-que-nao-existe")
	assert.Empty(t, e.applied)
	assert.Empty(t, str(e.db.rows[0].Model), "nada foi gravado")
}

func TestR4_RetirarDeviceNaoApaga(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	msg, err := e.g.Retire(t.Context(), 1, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "decommissioning")
	require.Len(t, e.applied, 1)
	require.Len(t, e.applied[0].Changes, 1)
	c := e.applied[0].Changes[0]
	assert.Equal(t, model.OpUpdate, c.Op, "retirar nunca apaga (R4)")
	assert.Equal(t, model.FieldStatus, c.Field)
	assert.Equal(t, "decommissioning", c.To)
	require.Len(t, e.db.rows, 1, "a linha do cadastro fica no banco")
	assert.True(t, e.db.rows[0].RetiredAt.Valid)
	assert.Equal(t, "chefe", *e.db.rows[0].RetiredBy)

	_, err = e.g.Retire(t.Context(), 1, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	_, err = e.g.Update(t.Context(), 1, novoSW, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))

	// Cadastro ainda pendente: só encerra a linha, nada vai ao NetBox.
	e.created = false
	in := novoSW
	in.IP = "192.0.2.90"
	_, err = e.g.Create(t.Context(), in, "chefe")
	require.NoError(t, err)
	msg, err = e.g.Retire(t.Context(), 2, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "encerrado")
	assert.Len(t, e.applied, 1)
}

func TestEdicaoDePendenteRodaOCicloDeNovo(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	e.created = false
	_, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	e.created = true
	in := novoSW
	in.Name = "SW-CENTRO-08"
	msg, err := e.g.Update(t.Context(), 1, in, "outro")
	require.NoError(t, err)
	assert.Contains(t, msg, "SW-CENTRO-08 criado no NetBox")
	assert.Equal(t, "outro", e.db.rows[0].UpdatedBy)
	require.NotNil(t, e.db.rows[0].NetboxID)
	assert.Len(t, e.cycles, 2)
}

func TestCadastroComCicloOcupadoFicaGravado(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	e.g.cycle = func(context.Context, string, []portalsrc.Device, model.Mode) (*cycleResult, error) {
		return nil, errCycleBusy
	}
	msg, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "próximo reconcile")
	assert.Len(t, e.db.rows, 1)

	e.g.mode = model.DryRun
	in := novoSW
	in.IP = "192.0.2.91"
	_, err = e.g.Create(t.Context(), in, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	assert.True(t, errors.As(err, new(*portal.DecisionError)))
}

func TestCadastroInexistente(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	_, err := e.g.Get(t.Context(), 9)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err))
	_, err = e.g.Retire(t.Context(), 9, "chefe")
	assert.Equal(t, http.StatusNotFound, statusOf(t, err))
}

func TestEscolhasDoCadastro(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	ch, err := e.g.Choices(t.Context())
	require.NoError(t, err)
	assert.Contains(t, ch.Platforms, "huawei-vrp")
	assert.Equal(t, "pop-centro", ch.Sites[0].Slug)
}

func TestCadastroComNomeDeOutroDeviceRecusado(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	e.nbNames["SW-CENTRO-01"] = 5
	in := novoSW
	in.Name = "SW-CENTRO-01"
	_, err := e.g.Create(t.Context(), in, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
	assert.Empty(t, e.db.rows)
	assert.Empty(t, e.cycles)

	// Sem nome, vale o derivado do IP.
	e.nbNames["DEV-192-0-2-77"] = 6
	_, err = e.g.Create(t.Context(), novoSW, "chefe")
	assert.Equal(t, http.StatusConflict, statusOf(t, err))
}

func TestCadastroVinculadoADeviceExistente(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	e.linked = 31
	msg, err := e.g.Create(t.Context(), novoSW, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "vinculado")
	require.NotNil(t, e.db.rows[0].NetboxID)
	assert.EqualValues(t, 31, *e.db.rows[0].NetboxID)
	assert.False(t, e.db.rows[0].RetiredAt.Valid, "o cadastro fica, ligado ao device")
}

// TestR5_EdicaoEsperaOCiclo: a edição de um device já criado segura a
// trava dos ciclos; com outro ciclo rodando, nada é gravado (um ciclo que
// leu o cadastro antes desfaria a edição).
func TestR5_EdicaoEsperaOCiclo(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	in := portal.DeviceInput{IP: "192.0.2.77", Name: "SW-NORTE-01", Site: "pop-centro", Role: "switch", Platform: "huawei-vrp"}

	e.g.lock = func(context.Context) (func(), error) { return nil, errCycleBusy }
	_, err := e.g.Update(t.Context(), 1, in, "chefe")
	var de *portal.DecisionError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, http.StatusConflict, de.Status)
	assert.Empty(t, e.applied)
	assert.NotEqual(t, "SW-NORTE-01", str(e.db.rows[0].Name), "nada é gravado com o ciclo rodando")

	held, released := 0, 0
	e.g.lock = func(context.Context) (func(), error) {
		held++
		return func() { released++ }, nil
	}
	_, err = e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Equal(t, 1, held)
	assert.Equal(t, 1, released)
	require.Len(t, e.applied, 1)
}
