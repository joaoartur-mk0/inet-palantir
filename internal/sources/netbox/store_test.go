package netbox

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

const (
	token    = "nbt_ficticio.token-que-nunca-pode-vazar"
	fixtures = "../../../testdata/netbox"
	golden   = fixtures + "/intended.golden.json"
)

var (
	limites = config.API{Concurrency: 2, Timeout: 5 * time.Second}
	agora   = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
)

// routes liga cada rota da API ao fixture capturado do NetBox local
// (testdata/netbox/README.md).
var routes = map[string]string{
	"/api/status/":                  "status.json",
	"/api/dcim/devices/":            "devices.json",
	"/api/dcim/interfaces/":         "interfaces.json",
	"/api/dcim/cables/":             "cables.json",
	"/api/ipam/ip-addresses/":       "ip-addresses.json",
	"/api/ipam/vlans/":              "vlans.json",
	"/api/dcim/sites/":              "sites.json",
	"/api/dcim/device-roles/":       "device-roles.json",
	"/api/dcim/manufacturers/":      "manufacturers.json",
	"/api/dcim/device-types/":       "device-types.json",
	"/api/dcim/platforms/":          "platforms.json",
	"/api/extras/tags/":             "tags.json",
	"/api/ipam/vlan-groups/":        "vlan-groups.json",
	"/api/wireless/wireless-links/": "wireless-links.json",
	"/api/dcim/cable-bundles/":      "cable-bundles.json",
}

// fakeNetBox serve os fixtures em GET e registra as requisições. Qualquer
// gravação inesperada falha o teste.
type fakeNetBox struct {
	t       *testing.T
	mu      sync.Mutex
	patches map[string][]byte
	calls   int
	allowW  bool
}

func (f *fakeNetBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	assert.Equal(f.t, "Bearer "+token, r.Header.Get("Authorization"))
	switch r.Method {
	case http.MethodGet:
		file, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail": "Not found."}`))
			return
		}
		b, err := os.ReadFile(filepath.Join(fixtures, file))
		require.NoError(f.t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	case http.MethodPatch:
		if !f.allowW {
			f.t.Errorf("gravação inesperada: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.patches[r.URL.Path] = body
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id": 1, "name": "x", "device_type": {}, "role": {}, "site": {}}`))
	default:
		f.t.Errorf("método inesperado: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func newStore(t *testing.T, h http.Handler) *Store {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	s, err := NewStore(srv.URL, limites, config.NewSecret(token), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	s.now = func() time.Time { return agora }
	return s
}

func TestSnapshotGolden(t *testing.T) {
	s := newStore(t, &fakeNetBox{t: t})
	got, err := s.Snapshot(context.Background())
	require.NoError(t, err)

	b, err := json.MarshalIndent(got, "", "  ")
	require.NoError(t, err)
	b = append(b, '\n')
	if *update {
		require.NoError(t, os.WriteFile(golden, b, 0o600))
	}
	want, err := os.ReadFile(filepath.Clean(golden))
	require.NoError(t, err, "rode go test ./internal/sources/netbox -update e revise o diff")
	assert.JSONEq(t, string(want), string(b))
}

func TestSnapshotMapeiaOSeed(t *testing.T) {
	s := newStore(t, &fakeNetBox{t: t})
	in, err := s.Snapshot(context.Background())
	require.NoError(t, err)

	byName := map[string]model.Device{}
	for _, d := range in.Devices {
		byName[d.Name] = d
	}
	require.Len(t, byName, 4)
	sw := byName["SW-CENTRO-01"]
	assert.Equal(t, model.PlatformHuaweiVRP, sw.Platform)
	assert.Equal(t, "POP-CENTRO", sw.Site)
	assert.Equal(t, "192.0.2.2", sw.MgmtIP.String())
	assert.Equal(t, "active", sw.Status)
	assert.Equal(t, []string{"monitorar"}, sw.Tags)
	assert.Equal(t, "padrao-huawei", sw.CredentialProfile)
	assert.Equal(t, "off", sw.Collect)
	assert.Positive(t, sw.IDs.NetBox)
	assert.Equal(t, model.PlatformDatacomDmOS, byName["SW-CENTRO-02"].Platform)

	var uplink *model.Interface
	for i, it := range in.Interfaces {
		if it.Device == "SW-CENTRO-01" && it.Name == "GigabitEthernet0/0/1" {
			uplink = &in.Interfaces[i]
		}
	}
	require.NotNil(t, uplink)
	assert.Equal(t, model.ModeTagged, uplink.Mode)
	require.NotNil(t, uplink.NativeVLAN)
	assert.Equal(t, uint16(100), *uplink.NativeVLAN)
	assert.Equal(t, []uint16{200}, uplink.TaggedVLANs)

	require.Len(t, in.Links, 2, "o cabo e o wireless link instalado; o planejado não é enlace")
	var l, wl model.Link
	for _, x := range in.Links {
		if x.Wireless {
			wl = x
		} else {
			l = x
		}
	}
	assert.Equal(t, model.LinkLLDP, l.Source)
	assert.Equal(t, model.LinkConnected, l.Status)
	assert.Equal(t, 7, wl.NetBoxID)
	assert.Equal(t, "RB-CENTRO-01", wl.A.Device)
	assert.Equal(t, []model.CatalogItem{{ID: 3, Slug: "RB-CENTRO-01 ↔ SW-CENTRO-01", Name: "RB-CENTRO-01 ↔ SW-CENTRO-01"}}, mustCatalog(t).CableBundles)
	assert.ElementsMatch(t, []string{"SW-CENTRO-01|GigabitEthernet0/0/1", "RB-CENTRO-01|sfp-sfpplus1"},
		[]string{l.A.Device + "|" + l.A.Interface, l.B.Device + "|" + l.B.Interface})

	assert.Len(t, in.IPs, 4)
	assert.Len(t, in.VLANs, 2)
}

func TestPingAutenticado(t *testing.T) {
	require.NoError(t, newStore(t, &fakeNetBox{t: t}).Ping(context.Background()))

	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail": "Invalid v2 token"}`))
	})
	err := newStore(t, h).Ping(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 403: Invalid v2 token")
	assert.NotContains(t, err.Error(), token)
}

func TestSnapshotScopeFiltraNoNetBox(t *testing.T) {
	var mu sync.Mutex
	queries := map[string]string{}
	f := &fakeNetBox{t: t}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries[r.URL.Path] = r.URL.Query().Get("device")
		mu.Unlock()
		f.ServeHTTP(w, r)
	})
	s := newStore(t, h)

	in, err := s.SnapshotScope(context.Background(), sources.Scope{Devices: []string{"rb-centro-01"}})
	require.NoError(t, err)
	require.Len(t, in.Devices, 1)
	assert.Equal(t, "RB-CENTRO-01", in.Devices[0].Name, "escopo sem caixa, nome exato no filtro")
	assert.Equal(t, "RB-CENTRO-01", queries["/api/dcim/interfaces/"])
	assert.Equal(t, "RB-CENTRO-01", queries["/api/ipam/ip-addresses/"])
	assert.Equal(t, "RB-CENTRO-01", queries["/api/dcim/cables/"])
	assert.Empty(t, queries["/api/dcim/devices/"], "devices vêm inteiros e são filtrados aqui")

	none, err := s.SnapshotScope(context.Background(), sources.Scope{Devices: []string{"NAO-EXISTE"}})
	require.NoError(t, err)
	assert.Empty(t, none.Devices)
}

func TestPaginacaoTerminaPeloCountComPaginaMenor(t *testing.T) {
	calls := 0
	got, err := pages(context.Background(), "/x/", func(_ context.Context, limit, offset int) (listPage[int], error) {
		calls++
		const total, maxPage = 1200, 500 // NetBox com MAX_PAGE_SIZE=500
		n := max(min(maxPage, limit, total-offset), 0)
		return page(http.StatusOK, nil, paginated(total, make([]int, n))), nil
	})
	require.NoError(t, err)
	assert.Len(t, got, 1200)
	assert.Equal(t, 3, calls)
}

func TestRespostaNaoJSONEErroNaoListaVazia(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>login</html>"))
	})
	_, err := newStore(t, h).Snapshot(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "não é JSON")
}

func TestSnapshotScopeCanonicalizaAPontaRemotaDoCabo(t *testing.T) {
	s := newStore(t, &fakeNetBox{t: t})
	in, err := s.SnapshotScope(context.Background(), sources.Scope{Devices: []string{"RB-CENTRO-01"}})
	require.NoError(t, err)
	require.Len(t, in.Links, 2)
	full, err := s.Snapshot(context.Background())
	require.NoError(t, err)
	assert.Equal(t, full.Links, in.Links, "mesmo cabo, mesmos nomes, com ou sem escopo")
}

func TestCaboPlanejadoNaoEEnlaceEsperado(t *testing.T) {
	planned := nbapi.CableStatusValuePlanned
	c := nbapi.Cable{Status: &struct {
		Label *nbapi.CableStatusLabel `json:"label,omitempty"`
		Value *nbapi.CableStatusValue `json:"value,omitempty"`
	}{Value: &planned}}
	assert.Nil(t, cableLinks(c, nil))
}

func TestIPDeGerenciaCaiParaIPv6(t *testing.T) {
	d := nbapi.Device{Name: new("SW-V6"), PrimaryIp6: &nbapi.BriefIPAddress{Address: "2001:db8::1/64"}}
	md, ok := device(d)
	require.True(t, ok)
	assert.Equal(t, "2001:db8::1", md.MgmtIP.String())
}

func mustCatalog(t *testing.T) model.Catalog {
	t.Helper()
	s := newStore(t, &fakeNetBox{t: t})
	cat, _, err := s.catalogWithBundles(context.Background())
	require.NoError(t, err)
	return cat
}

func TestCaboEmDesativacaoEntraComOStatus(t *testing.T) {
	v := nbapi.CableStatusValueDecommissioning
	id := int64(9)
	c := nbapi.Cable{Id: &id, Bundle: &nbapi.BriefCableBundle{Name: "A ↔ B"}}
	c.Status = &struct {
		Label *nbapi.CableStatusLabel `json:"label,omitempty"`
		Value *nbapi.CableStatusValue `json:"value,omitempty"`
	}{Value: &v}
	term := func(dev, ifn string) nbapi.GenericObject {
		return nbapi.GenericObject{ObjectType: "dcim.interface", Object: map[string]any{"name": ifn, "device": map[string]any{"name": dev}}}
	}
	c.ATerminations = &[]nbapi.GenericObject{term("A", "e1")}
	c.BTerminations = &[]nbapi.GenericObject{term("B", "e1")}
	links := cableLinks(c, map[string]string{})
	require.Len(t, links, 1)
	assert.Equal(t, model.LinkDecommissioning, links[0].Status)
	assert.Equal(t, "A ↔ B", links[0].Bundle)

	p := nbapi.CableStatusValuePlanned
	c.Status.Value = &p
	assert.Empty(t, cableLinks(c, map[string]string{}), "planejado não é enlace")
}

// semRotas responde 403 nas listas opcionais da M4.7.
type semRotas struct{ fakeNetBox }

func (f *semRotas) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/wireless/wireless-links/" || r.URL.Path == "/api/dcim/cable-bundles/" {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail": "You do not have permission to perform this action."}`))
		return
	}
	f.fakeNetBox.ServeHTTP(w, r)
}

func TestSemPermissaoEmWirelessEBundlesOCicloSegue(t *testing.T) {
	s := newStore(t, &semRotas{fakeNetBox{t: t}})
	in, err := s.SnapshotForImport(context.Background())
	require.NoError(t, err, "token sem permissão nas listas opcionais não derruba a leitura")
	assert.ElementsMatch(t, []string{UnreadableWireless, UnreadableBundles}, in.Unreadable)
	assert.Empty(t, in.Catalog.CableBundles)
	for _, l := range in.Links {
		assert.False(t, l.Wireless)
	}
}
