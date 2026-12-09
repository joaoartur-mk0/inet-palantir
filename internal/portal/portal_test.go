package portal

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
)

type fakeStore struct{}

func ts() pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), Valid: true}
}

func (fakeStore) LatestJobs(context.Context) ([]store.LatestJobsRow, error) {
	return []store.LatestJobsRow{{Kind: "reconcile", State: "completed", FinalizedAt: ts()}, {Kind: "provision_device", State: "retryable", LastError: "librenms fora"}}, nil
}

func (fakeStore) ListImportRuns(context.Context, int32) ([]store.ImportRun, error) {
	from := int64(6)
	return []store.ImportRun{
		{ID: 7, Trigger: "reconcile-agendado", Mode: "dry-run", Scope: "all", StartedAt: ts(), Summary: []byte(`{"mudancas":2,"gravadas":0,"nao_gravadas":0,"nao_resolvidos":1}`), RowsFrom: &from},
		{ID: 6, Trigger: "import", Mode: "apply", Scope: "all", StartedAt: ts(), Summary: []byte(`{}`)},
	}, nil
}

func (fakeStore) GetImportRun(_ context.Context, id int64) (store.ImportRun, error) {
	if id != 7 {
		return store.ImportRun{}, pgx.ErrNoRows
	}
	from := int64(6)
	return store.ImportRun{ID: 7, Trigger: "reconcile-agendado", Mode: "dry-run", StartedAt: ts(), Summary: []byte(`{}`), RowsFrom: &from}, nil
}

func (fakeStore) SearchImportRows(_ context.Context, a store.SearchImportRowsParams) ([]store.ImportRow, error) {
	rows := []store.ImportRow{
		{RunID: 6, Seq: 0, Sheet: "devices", Object: "SW-CENTRO-01", Field: "serial", Chosen: "ABC", Action: "atualizar"},
		{RunID: 6, Seq: 1, Sheet: "interfaces", Object: "SW-CENTRO-01|ge1", Field: "descricao", Chosen: "<script>x</script>", Action: "criar"},
	}
	var out []store.ImportRow
	for _, r := range rows {
		if a.RunID != r.RunID || (a.Action != "" && a.Action != r.Action) || (a.Object != "" && !strings.Contains(r.Object, a.Object)) {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func (fakeStore) ListPendingItems(context.Context, store.ListPendingItemsParams) ([]store.PendingItem, error) {
	return []store.PendingItem{{ID: 1, Kind: "import_sem_site", ObjectKey: "SW-NOVO-01", ObservedValue: []byte(`{"detalhe":"sem regra de site"}`), Source: "import", Status: "open", FirstSeen: ts(), LastSeen: ts()}}, nil
}

func (fakeStore) ListOpenFindings(context.Context, int32) ([]store.Finding, error) {
	return []store.Finding{{Kind: "collect_failed", Severity: "warning", ObjectKey: "OLT-01", Detail: []byte(`{"erro":"timeout"}`), LastSeen: ts()}}, nil
}

func (fakeStore) DeviceIDMapsByName(_ context.Context, name string) ([]store.IDMap, error) {
	id, lid := int32(42), int32(9001)
	if !strings.Contains("SW-CENTRO-01", strings.ToUpper(name)) {
		return nil, nil
	}
	return []store.IDMap{{Kind: "device", CanonicalKey: "SW-CENTRO-01", NetboxID: &id, LibrenmsID: &lid}}, nil
}

func (fakeStore) ProvisioningLogByDevice(context.Context, store.ProvisioningLogByDeviceParams) ([]store.ProvisioningLog, error) {
	return []store.ProvisioningLog{{NetboxID: 42, Target: "librenms", Action: "ensure", Mode: "apply", Result: "ok", CreatedAt: ts()}}, nil
}

func (fakeStore) PendingItemsByObject(context.Context, []string) ([]store.PendingItem, error) {
	return nil, nil
}

func portalRouter(t *testing.T, approver bool) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h, err := New(fakeStore{}, "0.5.0-teste", slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	r := gin.New()
	ac := api.AuthConfig{DevUser: "noc", UserHeader: "X-Forwarded-User", Log: slog.New(slog.DiscardHandler),
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	if approver {
		ac.Approvers = []string{"noc"}
	}
	h.Register(r.Group("/", api.Authenticate(ac)))
	return r
}

func get(t *testing.T, r *gin.Engine, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.RemoteAddr = "10.0.0.9:4000"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	b, _ := io.ReadAll(w.Body)
	return w.Code, string(b)
}

func TestPaginasDoPortal(t *testing.T) {
	r := portalRouter(t, false)
	for path, want := range map[string]string{
		"/":                              "librenms fora",
		"/execucoes":                     "reconcile-agendado",
		"/execucoes/7":                   "SW-CENTRO-01",
		"/execucoes/7/linhas?acao=criar": "SW-CENTRO-01|ge1",
		"/pendencias":                    "SW-NOVO-01",
		"/mudancas":                      "serial",
		"/equipamento?nome=centro":       "9001",
	} {
		code, body := get(t, r, path)
		assert.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, want, path)
	}
	code, _ := get(t, r, "/execucoes/99")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestPortalEscapaOQueVemDosEquipamentos(t *testing.T) {
	_, body := get(t, portalRouter(t, false), "/execucoes/7")
	assert.NotContains(t, body, "<script>x</script>", "descrição de porta não vira HTML")
	assert.Contains(t, body, "&lt;script&gt;")
}

func TestSoApproverVeOsBotoes(t *testing.T) {
	_, viewer := get(t, portalRouter(t, false), "/pendencias")
	assert.NotContains(t, viewer, "Aprovar")
	assert.NotContains(t, viewer, "/gerencia")
	// Sem as decisões ligadas (Manage e Decider), nenhum botão aparece.
	_, approver := get(t, portalRouter(t, true), "/pendencias")
	assert.NotContains(t, approver, "Aprovar")
}

func TestPortalServeOHtmxEmbutido(t *testing.T) {
	code, body := get(t, portalRouter(t, false), "/static/htmx-2.0.11.min.js")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "htmx")
}

func TestLayoutTemIdentidadeVisualEAlternadorDeTema(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/pendencias")
	require.Equal(t, http.StatusOK, code)
	// tema.js vem antes do CSS, no <head>, para a página não piscar.
	assert.Regexp(t, `(?s)<head>.*/static/tema\.js.*/static/palantir\.css.*</head>`, body)
	assert.Contains(t, body, `data-alterna-tema`)
	assert.Contains(t, body, `aria-label="INET Internet Fibra Óptica"`)
	assert.Contains(t, body, `<a href="/pendencias" aria-current="page">Pendências</a>`)
	assert.Contains(t, body, `<a href="/mapa">Mapa</a>`)

	for path, want := range map[string]string{
		"/static/palantir.css":                         "--inet-navy:#03256C",
		"/static/tema.js":                              "palantir-tema",
		"/static/fonts/poppins-latin-400-normal.woff2": "wOF2",
		"/static/fonts/poppins-OFL.txt":                "Open Font License",
	} {
		code, body := get(t, r, path)
		assert.Equal(t, http.StatusOK, code, path)
		assert.Contains(t, body, want, path)
	}
}

func TestAPIStatusEPendencias(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/api/v1/status")
	require.Equal(t, http.StatusOK, code)
	var st struct {
		Version string
		Jobs    []struct{ Kind, State string }
		Runs    []struct{ ID int64 }
	}
	require.NoError(t, json.Unmarshal([]byte(body), &st))
	assert.Equal(t, "0.5.0-teste", st.Version)
	assert.Len(t, st.Jobs, 2)
	assert.Len(t, st.Runs, 2)

	code, body = get(t, r, "/api/v1/pending?status=open")
	require.Equal(t, http.StatusOK, code)
	var items []struct {
		ID        int64  `json:"id"`
		ObjectKey string `json:"object_key"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &items))
	require.Len(t, items, 1)
	assert.Equal(t, "SW-NOVO-01", items[0].ObjectKey)
}

func (fakeStore) DeviceImportRows(_ context.Context, a store.DeviceImportRowsParams) ([]store.ImportRow, error) {
	return []store.ImportRow{{RunID: a.RunID, Sheet: "devices", Object: a.Device, Field: "serial", Chosen: "ABC", Action: "atualizar"}}, nil
}

func TestAPIPendenciasTodas(t *testing.T) {
	code, _ := get(t, portalRouter(t, false), "/api/v1/pending?status=todas")
	assert.Equal(t, http.StatusOK, code)
	assert.Empty(t, pendingStatus("todas"))
	assert.Equal(t, "open", pendingStatus("open"))
}

func (fakeStore) LatestTopologySnapshot(context.Context) (store.LatestTopologySnapshotRow, error) {
	snap := topology.Snapshot{
		TakenAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Devices: []topology.Device{{Name: "RB-CENTRO-01", Site: "pop-centro", Role: "rb", IP: "10.0.0.1", MAC: "02:00:00:00:00:01",
			Vendor: "MikroTik", Model: "CCR2004", VLANs: []topology.VLANRef{{ID: 10, Name: "gerencia"}},
			Interfaces: []topology.Interface{{Name: "ether1", Mode: "tagged", Tagged: []uint16{10}}}}, {Name: "SW-<b>X</b>", Site: "pop-centro"}, {Name: "RB-NORTE-01", Site: "pop-norte"}},
		Links: []topology.Link{
			{A: topology.End{Device: "RB-CENTRO-01", Interface: "ether1"}, B: topology.End{Device: "SW-<b>X</b>", Interface: "ge1"}, Cable: true, Observed: true, BothSides: true},
			{A: topology.End{Device: "RB-CENTRO-01", Interface: "sfp1"}, B: topology.End{Device: "RB-NORTE-01", Interface: "sfp1"}, Cable: true},
		},
	}
	raw, _ := json.Marshal(snap)
	return store.LatestTopologySnapshotRow{Payload: raw}, nil
}

func (fakeStore) LatestTopologySnapshotID(context.Context) (int64, error) { return 1, nil }

func TestMapaFisico(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/mapa")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<option value="pop-centro" selected>`, "sem site, o primeiro")
	assert.Contains(t, body, "/static/cytoscape-3.35.0.min.js")
	assert.Contains(t, body, "devices: 3 · enlaces: 2")
	// Tela de topologia: script estático, filtros, inspeção e só as
	// exportações que o Palantir já gera.
	assert.Contains(t, body, `<script src="/static/mapa.js"></script>`)
	assert.Contains(t, body, `data-site="pop-centro" data-vlan=""`)
	for _, id := range []string{`id="filtro-role"`, `id="filtro-estado"`, `id="agrupar"`, `id="busca"`, `id="inspetor"`, `data-zoom="fit"`} {
		assert.Contains(t, body, id)
	}
	assert.Contains(t, body, `href="/export/topologia.dot?site=pop-centro"`)
	assert.Contains(t, body, `href="/export/topologia.drawio?site=pop-centro"`)
	assert.NotContains(t, body, "<script>", "nenhum script inline")
	code, js := get(t, r, "/static/mapa.js")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, js, "textContent", "nomes dos equipamentos só como texto")
	assert.NotContains(t, js, "innerHTML")
	// Caixa com nome e IP; o inspetor busca o detalhe do device.
	assert.Contains(t, js, "/api/v1/map/device?nome=")
	assert.Contains(t, js, "n.id + '\\n' + ip")
	for _, campo := range []string{"'MAC'", "'Fabricante'", "'Modelo'", "'VLANs · '", "'Interfaces · '"} {
		assert.Contains(t, js, campo)
	}
	assert.Contains(t, body, "Buscar device, IP,")

	code, body = get(t, r, "/api/v1/map?site=pop-norte")
	require.Equal(t, http.StatusOK, code)
	var m topology.Map
	require.NoError(t, json.Unmarshal([]byte(body), &m))
	assert.Equal(t, "pop-norte", m.Site)
	require.Len(t, m.Edges, 1)
	assert.Equal(t, topology.StateNoLink, m.Edges[0].State)

	code, _ = get(t, r, "/static/cytoscape-3.35.0.min.js")
	assert.Equal(t, http.StatusOK, code)
}

type semSiteStore struct{ fakeStore }

func (semSiteStore) LatestTopologySnapshot(context.Context) (store.LatestTopologySnapshotRow, error) {
	raw, _ := json.Marshal(topology.Snapshot{Devices: []topology.Device{{Name: "X"}}})
	return store.LatestTopologySnapshotRow{Payload: raw}, nil
}

func TestMapaSemDevicesComSite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h, err := New(semSiteStore{}, "t", slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	r := gin.New()
	h.Register(r.Group("/", api.Authenticate(api.AuthConfig{DevUser: "noc", UserHeader: "X-Forwarded-User", Log: slog.New(slog.DiscardHandler)})))
	code, body := get(t, r, "/mapa")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "Nenhum device da foto tem site no NetBox.")
	assert.NotContains(t, body, "cytoscape-3.35.0.min.js")
}

func TestAPIDetalheDoDevice(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/api/v1/map/device?nome=RB-CENTRO-01")
	require.Equal(t, http.StatusOK, code)
	var d topology.Device
	require.NoError(t, json.Unmarshal([]byte(body), &d))
	assert.Equal(t, "10.0.0.1", d.IP)
	assert.Equal(t, "02:00:00:00:00:01", d.MAC)
	assert.Equal(t, "CCR2004", d.Model)
	assert.Equal(t, []topology.VLANRef{{ID: 10, Name: "gerencia"}}, d.VLANs)
	require.Len(t, d.Interfaces, 1)

	code, body = get(t, r, "/api/v1/map/device?nome=NAO-EXISTE")
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, body, "fora da última foto")
	code, _ = get(t, r, "/api/v1/map/device")
	assert.Equal(t, http.StatusBadRequest, code)

	// Com a foto do mapa aberto: a mesma responde; outra, 409.
	code, _ = get(t, r, "/api/v1/map/device?nome=RB-CENTRO-01&foto=2026-12-01T10:00:00Z")
	assert.Equal(t, http.StatusOK, code)
	code, body = get(t, r, "/api/v1/map/device?nome=RB-CENTRO-01&foto=2026-12-01T11:00:00Z")
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "recarregue")
	code, _ = get(t, r, "/api/v1/map/device?nome=RB-CENTRO-01&foto=lixo")
	assert.Equal(t, http.StatusConflict, code)

	code, body = get(t, r, "/api/v1/map?site=pop-centro")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"ip":"10.0.0.1"`, "o nó do mapa leva o IP")
}

type semFotoStore struct{ fakeStore }

func (semFotoStore) LatestTopologySnapshot(context.Context) (store.LatestTopologySnapshotRow, error) {
	return store.LatestTopologySnapshotRow{}, pgx.ErrNoRows
}

func (semFotoStore) LatestTopologySnapshotID(context.Context) (int64, error) { return 0, pgx.ErrNoRows }

func TestAPIDetalheSemFoto(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h, err := New(semFotoStore{}, "t", slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	r := gin.New()
	h.Register(r.Group("/", api.Authenticate(api.AuthConfig{DevUser: "noc", UserHeader: "X-Forwarded-User", Log: slog.New(slog.DiscardHandler)})))
	code, body := get(t, r, "/api/v1/map/device?nome=RB-CENTRO-01")
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, body, "ainda não há foto")
}

// contaFotoStore conta quantas vezes a foto inteira é lida.
type contaFotoStore struct {
	fakeStore
	id    *int64
	lidas *int
}

func (s contaFotoStore) LatestTopologySnapshotID(context.Context) (int64, error) { return *s.id, nil }

func (s contaFotoStore) LatestTopologySnapshot(ctx context.Context) (store.LatestTopologySnapshotRow, error) {
	*s.lidas++
	row, err := s.fakeStore.LatestTopologySnapshot(ctx)
	row.ID = *s.id
	return row, err
}

func TestFotoLidaUmaVezPorID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	id, lidas := int64(7), 0
	h, err := New(contaFotoStore{id: &id, lidas: &lidas}, "t", slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	r := gin.New()
	h.Register(r.Group("/", api.Authenticate(api.AuthConfig{DevUser: "noc", UserHeader: "X-Forwarded-User", Log: slog.New(slog.DiscardHandler)})))
	for _, u := range []string{"/api/v1/map", "/api/v1/map/device?nome=RB-CENTRO-01", "/mapa"} {
		code, _ := get(t, r, u)
		require.Equal(t, http.StatusOK, code, u)
	}
	assert.Equal(t, 1, lidas, "mesma foto: lida e decodificada uma vez")
	id = 8
	code, _ := get(t, r, "/api/v1/map/device?nome=RB-CENTRO-01")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 2, lidas, "foto nova: lida de novo")
}
