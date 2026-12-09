package portal

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// testPaths: VLAN 10 completa a partir do RB e VLAN 20 sem origem, com um
// nome que tenta virar HTML.
func testPaths() []vlanpath.Path {
	return []vlanpath.Path{
		{VLAN: 10, Name: "clientes", Status: vlanpath.StatusComplete,
			Origins: []model.VLANOrigin{{VLAN: 10, Device: "RB-CENTRO-01", Interface: "vlan10", Kind: model.OriginGateway}},
			Hops:    []vlanpath.Hop{{Device: "SW-CENTRO-01", InIf: "ge1", From: "RB-CENTRO-01", OutIf: "ether1", Tagged: true}}},
		{VLAN: 20, Name: "<b>gerencia</b>", Status: vlanpath.StatusNoOrigin, Hops: []vlanpath.Hop{}, Unreached: []string{"SW-CENTRO-01"}},
	}
}

func pathRow(p vlanpath.Path) (hops, detail []byte) {
	hops, _ = json.Marshal(p.Hops)
	var m map[string]any
	raw, _ := json.Marshal(p)
	_ = json.Unmarshal(raw, &m)
	delete(m, "hops")
	detail, _ = json.Marshal(m)
	return hops, detail
}

func (fakeStore) ListVLANPaths(context.Context) ([]store.ListVLANPathsRow, error) {
	var out []store.ListVLANPathsRow
	for _, p := range testPaths() {
		h, d := pathRow(p)
		out = append(out, store.ListVLANPathsRow{VlanID: int32(p.VLAN), Status: string(p.Status), Hops: h, Detail: d, ComputedAt: ts()})
	}
	return out, nil
}

func (fakeStore) GetVLANPath(_ context.Context, id int32) (store.GetVLANPathRow, error) {
	for _, p := range testPaths() {
		if int32(p.VLAN) == id {
			h, d := pathRow(p)
			return store.GetVLANPathRow{VlanID: id, Status: string(p.Status), Hops: h, Detail: d, ComputedAt: ts()}, nil
		}
	}
	return store.GetVLANPathRow{}, pgx.ErrNoRows
}

func (fakeStore) FindingsByVLAN(_ context.Context, vlan string) ([]store.Finding, error) {
	if vlan != "20" {
		return nil, nil
	}
	d, _ := json.Marshal(vlanpath.FindingDetail{Origem: vlanpath.FindingOrigin, VLAN: 20, Texto: "VLAN 20 sem <i>origem</i>"})
	return []store.Finding{{Kind: vlanpath.KindNoOrigin, Severity: vlanpath.SeverityInfo, ObjectKey: "vlan:20", Detail: d, LastSeen: ts()}}, nil
}

func TestPaginasDeVLAN(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/vlans")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<a href="/vlans/10">10</a>`)
	assert.Contains(t, body, "completo (1)")
	assert.Contains(t, body, "&lt;b&gt;gerencia&lt;/b&gt;", "nome da VLAN não vira HTML")

	_, body = get(t, r, "/vlans?status=no_origin")
	assert.NotContains(t, body, `href="/vlans/10"`)
	assert.Contains(t, body, `href="/vlans/20"`)
	_, body = get(t, r, "/vlans?q=clientes")
	assert.Contains(t, body, `href="/vlans/10"`)
	assert.NotContains(t, body, `href="/vlans/20"`)

	code, body = get(t, r, "/vlans/10")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "VLAN 10 · clientes")
	assert.Contains(t, body, "RB-CENTRO-01")
	assert.Contains(t, body, "/static/cytoscape-3.35.0.min.js")
	assert.Contains(t, body, `<script src="/static/vlan.js"></script>`)
	assert.Contains(t, body, `data-vlan="10"`)
	assert.NotContains(t, body, "<script>", "nenhum script inline")
	assert.Contains(t, body, "/export/vlan/10.drawio")

	code, body = get(t, r, "/vlans/20")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "sem origem")
	assert.Contains(t, body, "VLAN 20 sem &lt;i&gt;origem&lt;/i&gt;")
	assert.NotContains(t, body, "cytoscape", "sem passos, sem mapa")

	for _, path := range []string{"/vlans/99", "/vlans/abc", "/vlans/5000"} {
		code, _ = get(t, r, path)
		assert.Equal(t, http.StatusNotFound, code, path)
	}
}

func TestAPIDeVLAN(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/api/v1/vlans?status=complete")
	require.Equal(t, http.StatusOK, code)
	var list []vlanSummary
	require.NoError(t, json.Unmarshal([]byte(body), &list))
	require.Len(t, list, 1)
	assert.Equal(t, []string{"RB-CENTRO-01"}, list[0].Origins)
	assert.Equal(t, 1, list[0].Hops)

	code, body = get(t, r, "/api/v1/vlans/global/20/path")
	require.Equal(t, http.StatusOK, code)
	var p vlanPathResponse
	require.NoError(t, json.Unmarshal([]byte(body), &p))
	assert.Equal(t, vlanpath.StatusNoOrigin, p.Status)
	assert.Equal(t, []string{"SW-CENTRO-01"}, p.Unreached)
	require.Len(t, p.Findings, 1)
	assert.Equal(t, vlanpath.KindNoOrigin, p.Findings[0].Kind)

	for _, path := range []string{"/api/v1/vlans/global/99/path", "/api/v1/vlans/outro/10/path", "/api/v1/vlans/global/0/path"} {
		code, _ = get(t, r, path)
		assert.Equal(t, http.StatusNotFound, code, path)
	}
}

func TestEquipamentoMostraAsVLANs(t *testing.T) {
	_, body := get(t, portalRouter(t, false), "/equipamento?nome=centro")
	assert.Contains(t, body, `<a href="/vlans/10">10</a></td><td>clientes</td><td>no caminho</td>`)
	assert.Contains(t, body, "não alcançado")
}

func TestVLANsDoDeviceComparamComoEntreFontes(t *testing.T) {
	var paths []storedPath
	for _, p := range testPaths() {
		paths = append(paths, storedPath{Path: p})
	}
	got := deviceVLANs(paths, "rb-centro-01.inet.local#7")
	require.Len(t, got, 1)
	assert.Equal(t, "origem", got[0].Role)
	assert.Empty(t, deviceVLANs(paths, "OUTRO"))
}

func TestMapaComTodosOsPOPsEVLAN(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/mapa?site=*")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<option value="*" selected>todos os POPs</option>`)
	assert.Contains(t, body, "devices: 3 · enlaces: 2")

	_, body = get(t, r, "/mapa?vlan=10")
	assert.Contains(t, body, `<option value="*" selected>`, "VLAN sem POP: todos")
	assert.Contains(t, body, `VLAN 10 (<a href="/vlans/10">caminho</a>)`)
	assert.Contains(t, body, `data-vlan="10"`)

	_, body = get(t, r, "/mapa?vlan=abc")
	assert.NotContains(t, body, "VLAN abc")
	assert.Contains(t, body, `<option value="pop-centro" selected>`)

	code, body = get(t, r, "/api/v1/map?vlan=10")
	require.Equal(t, http.StatusOK, code)
	var m struct {
		Site  string `json:"site"`
		Nodes []any  `json:"nodes"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &m))
	assert.Equal(t, "*", m.Site)
	assert.Len(t, m.Nodes, 3)
}

// vlanRuimStore: uma linha de vlan_paths ilegível e, com falhar, a consulta
// inteira falhando.
type vlanRuimStore struct {
	fakeStore
	falhar bool
}

func (s vlanRuimStore) ListVLANPaths(ctx context.Context) ([]store.ListVLANPathsRow, error) {
	if s.falhar {
		return nil, errors.New("banco fora")
	}
	rows, _ := s.fakeStore.ListVLANPaths(ctx)
	return append(rows, store.ListVLANPathsRow{VlanID: 30, Detail: []byte("{quebrado"), ComputedAt: ts()}), nil
}

func routerCom(t *testing.T, s Store) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h, err := New(s, "t", slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	r := gin.New()
	h.Register(r.Group("/", api.Authenticate(api.AuthConfig{DevUser: "noc", UserHeader: "X-Forwarded-User", Log: slog.New(slog.DiscardHandler)})))
	return r
}

func TestVLANIlegivelNaoDerrubaAsPaginas(t *testing.T) {
	r := routerCom(t, vlanRuimStore{})
	code, body := get(t, r, "/vlans")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `href="/vlans/10"`, "as legíveis aparecem")

	r = routerCom(t, vlanRuimStore{falhar: true})
	code, body = get(t, r, "/equipamento?nome=SW-CENTRO-01")
	require.Equal(t, http.StatusOK, code, "sem as VLANs, o resto da página aparece")
	assert.Contains(t, body, "SW-CENTRO-01")
}
