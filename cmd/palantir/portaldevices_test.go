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
		Role: a.Role, CredentialProfile: a.CredentialProfile, Description: a.Description, Monitored: a.Monitored, CreatedBy: a.UserName, UpdatedBy: a.UserName}
	f.rows = append(f.rows, r)
	return r, nil
}

func (f *fakeRegistryDB) UpdatePortalDevice(_ context.Context, a store.UpdatePortalDeviceParams) (store.PortalDevice, error) {
	r := f.find(a.ID)
	if r == nil || r.RetiredAt.Valid {
		return store.PortalDevice{}, pgx.ErrNoRows
	}
	r.MgmtIp, r.Name, r.Platform, r.Model, r.Site, r.Role = a.MgmtIp, a.Name, a.Platform, a.Model, a.Site, a.Role
	r.CredentialProfile, r.Description, r.UpdatedBy, r.Monitored = a.CredentialProfile, a.Description, a.UserName, a.Monitored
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

type registryEnv struct {
	g        *registry
	db       *fakeRegistryDB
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
	e := &registryEnv{db: &fakeRegistryDB{}, nbIPs: map[netip.Addr]int{}, nbDevs: map[int]*model.Device{}, nbNames: map[string]int{}, created: true, logs: &bytes.Buffer{}}
	e.g = &registry{
		db: e.db, mode: mode, log: slog.New(slog.NewJSONHandler(e.logs, nil)),
		profiles: []string{"padrao-huawei", "padrao-mikrotik"},
		catalog: func(context.Context) (model.Catalog, error) {
			return model.Catalog{
				Sites:     []model.CatalogItem{{Slug: "pop-centro", Name: "POP-CENTRO"}},
				Roles:     []model.CatalogItem{{Slug: "switch", Name: "Switch"}},
				Platforms: []model.CatalogItem{{ID: 3, Slug: "huawei-vrp"}, {ID: 4, Slug: "routeros-v7"}},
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

var novoSW = portal.DeviceInput{IP: "192.0.2.77", Profile: "padrao-huawei", Platform: "huawei-vrp", Site: "pop-centro", Role: "switch", Monitored: true}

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
	assert.Equal(t, "padrao-huawei", e.cycles[0][0].Profile)
	assert.Empty(t, e.journals)

	// Alterar e retirar em dry-run também não gravam nada.
	e.db.rows = []store.PortalDevice{{ID: 1, MgmtIp: netip.MustParseAddr("192.0.2.78"), Platform: new("huawei-vrp"), CredentialProfile: new("padrao-huawei"),
		NetboxID: new(int32(9)), Monitored: true}}
	e.nbDevs[9] = &model.Device{Name: "SW-X", Status: "active", Platform: "huawei-vrp", CredentialProfile: "padrao-huawei"}
	msg, err = e.g.Update(t.Context(), 1, portal.DeviceInput{IP: "192.0.2.78", Platform: "huawei-vrp", Profile: "padrao-mikrotik", Monitored: true}, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "credential_profile")
	assert.Equal(t, "padrao-huawei", str(e.db.rows[0].CredentialProfile))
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
		"sem IP":             {Profile: "padrao-huawei"},
		"IP inválido":        {IP: "10.0.0.300", Profile: "padrao-huawei"},
		"loopback":           {IP: "127.0.0.1", Profile: "padrao-huawei"},
		"sem perfil":         {IP: "192.0.2.1"},
		"perfil inexistente": {IP: "192.0.2.1", Profile: "nao-existe"},
		"platform estranha":  {IP: "192.0.2.1", Profile: "padrao-huawei", Platform: "windows"},
		"site inexistente":   {IP: "192.0.2.1", Profile: "padrao-huawei", Site: "lua"},
		"role inexistente":   {IP: "192.0.2.1", Profile: "padrao-huawei", Role: "nave"},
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
		Platform: new("huawei-vrp"), CredentialProfile: new("padrao-huawei"), NetboxID: new(int32(77)), CreatedBy: "chefe"}}
	e.db.nextID = 1
	e.nbDevs[77] = &model.Device{Name: "SW-CENTRO-07", Status: "active", Platform: "huawei-vrp", CredentialProfile: "padrao-huawei",
		Tags: []string{"monitorar"}}
}

func TestR5_EdicaoNaoMudaNomeSiteRoleNemTags(t *testing.T) {
	e := newRegistryEnv(t, model.Apply)
	createdRow(e)
	base := portal.DeviceInput{IP: "192.0.2.77", Site: "pop-centro", Role: "switch", Platform: "huawei-vrp", Profile: "padrao-huawei"}
	for name, mut := range map[string]func(*portal.DeviceInput){
		"nome":          func(in *portal.DeviceInput) { in.Name = "SW-NOVO" },
		"site":          func(in *portal.DeviceInput) { in.Site = "" },
		"role":          func(in *portal.DeviceInput) { in.Role = "router" },
		"ip":            func(in *portal.DeviceInput) { in.IP = "192.0.2.99" },
		"modelo":        func(in *portal.DeviceInput) { in.Model = "S5735" },
		"tag monitorar": func(in *portal.DeviceInput) { in.Monitored = true },
	} {
		t.Run(name, func(t *testing.T) {
			in := base
			mut(&in)
			_, err := e.g.Update(t.Context(), 1, in, "chefe")
			assert.Equal(t, http.StatusConflict, statusOf(t, err))
		})
	}
	assert.Empty(t, e.applied)

	in := base
	in.Profile, in.Platform, in.Description = "padrao-mikrotik", "routeros-v7", "rack 2"
	msg, err := e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "SW-CENTRO-07")
	require.Len(t, e.applied, 1)
	fields := map[string]string{}
	for _, c := range e.applied[0].Changes {
		assert.Equal(t, model.OpUpdate, c.Op)
		assert.Equal(t, 77, c.ObjectID)
		assert.False(t, model.IsProtected(c.Field), "campo protegido %s (R5)", c.Field)
		fields[c.Field] = c.To
	}
	assert.Equal(t, map[string]string{model.FieldCredentialProfile: "padrao-mikrotik", model.FieldPlatform: "routeros-v7",
		model.FieldDescription: "rack 2"}, fields)
	assert.Equal(t, 4, e.applied[0].Refs[model.RefKey(model.KindPlatform, "routeros-v7")])
	assert.Equal(t, "padrao-mikrotik", str(e.db.rows[0].CredentialProfile))
	require.Len(t, e.journals, 1)

	// Sem mudança: nada é gravado.
	e.nbDevs[77].CredentialProfile, e.nbDevs[77].Platform = "padrao-mikrotik", "routeros-v7"
	msg, err = e.g.Update(t.Context(), 1, in, "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "nada mudou")
	assert.Len(t, e.applied, 1)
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
	assert.Equal(t, []string{"padrao-huawei", "padrao-mikrotik"}, ch.Profiles)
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
