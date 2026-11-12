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
	"strings"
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
	"/api/status/":            "status.json",
	"/api/dcim/devices/":      "devices.json",
	"/api/dcim/interfaces/":   "interfaces.json",
	"/api/dcim/cables/":       "cables.json",
	"/api/ipam/ip-addresses/": "ip-addresses.json",
	"/api/ipam/vlans/":        "vlans.json",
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

	require.Len(t, in.Links, 1)
	l := in.Links[0]
	assert.Equal(t, model.LinkLLDP, l.Source)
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

func changes() []model.Change {
	return []model.Change{
		{Kind: "device", ObjectID: 7, Object: "SW-CENTRO-01", Field: model.FieldSerial, From: "", To: "SN00000003", Origin: model.OriginLibreNMS},
		{Kind: "device", ObjectID: 7, Object: "SW-CENTRO-01", Field: model.FieldLibreNMSID, To: "4", Origin: model.OriginLibreNMS},
		{Kind: "device", ObjectID: 3, Object: "RB-CENTRO-01", Field: model.FieldNetdiscoIP, To: "192.0.2.1", Origin: model.OriginNetdisco},
		{Kind: "device", ObjectID: 3, Object: "RB-CENTRO-01", Field: model.FieldLastSeen, To: "2026-11-10T12:00:00Z"},
	}
}

func TestR2_DryRunNaoChamaAPI(t *testing.T) {
	f := &fakeNetBox{t: t} // falha o teste se receber gravação
	s := newStore(t, f)

	res, err := s.Apply(context.Background(), changes(), model.DryRun)
	require.NoError(t, err)
	assert.Equal(t, model.DryRun, res.Mode)
	assert.Equal(t, changes(), res.Planned)
	assert.Empty(t, res.Applied)
	assert.Zero(t, f.calls, "dry-run não faz nenhuma requisição")
}

func TestApplyUmPatchPorDevice(t *testing.T) {
	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	s := newStore(t, f)

	res, err := s.Apply(context.Background(), changes(), model.Apply)
	require.NoError(t, err)
	assert.Len(t, res.Applied, 4)
	require.Len(t, f.patches, 2)
	assert.JSONEq(t, `{"serial": "SN00000003", "custom_fields": {"librenms_id": 4}}`, string(f.patches["/api/dcim/devices/7/"]))
	assert.JSONEq(t, `{"custom_fields": {"netdisco_ip": "192.0.2.1", "last_seen": "2026-11-10T12:00:00Z"}}`, string(f.patches["/api/dcim/devices/3/"]))
}

func TestR5_ApplyRecusaCampoForaDaLista(t *testing.T) {
	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	s := newStore(t, f)
	cs := append(changes(), model.Change{Kind: "device", ObjectID: 7, Object: "SW-CENTRO-01", Field: "description", To: "x"})

	_, err := s.Apply(context.Background(), cs, model.Apply)
	require.ErrorIs(t, err, ErrFieldNotAutomatic)
	assert.Zero(t, f.calls, "nada é gravado se uma mudança for recusada")

	_, err = s.Apply(context.Background(), []model.Change{{Kind: "interface", ObjectID: 1, Field: model.FieldSerial}}, model.Apply)
	require.Error(t, err)
	_, err = s.Apply(context.Background(), changes(), model.Mode("talvez"))
	require.Error(t, err)
	assert.Zero(t, f.calls)
}

func TestApplyValidaValores(t *testing.T) {
	s := newStore(t, &fakeNetBox{t: t})
	for _, c := range []model.Change{
		{Kind: "device", ObjectID: 1, Field: model.FieldLibreNMSID, To: "abc"},
		{Kind: "device", ObjectID: 1, Field: model.FieldNetdiscoIP, To: "não-é-ip"},
		{Kind: "device", ObjectID: 1, Field: model.FieldLastSeen, To: "ontem"},
	} {
		_, err := s.Apply(context.Background(), []model.Change{c}, model.DryRun)
		require.Error(t, err, c.Field)
	}
}

func TestApplyErroDoNetBoxNaoEscondeOsDemais(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if strings.Contains(r.URL.Path, "/3/") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"detail": "campo inválido"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id": 7, "device_type": {}, "role": {}, "site": {}}`))
	})
	res, err := newStore(t, h).Apply(context.Background(), changes(), model.Apply)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "PATCH /api/dcim/devices/3/: HTTP 400")
	assert.Len(t, res.Applied, 2, "o device 7 foi gravado")
	assert.Len(t, paths, 2)
}

func TestApplyGravaFirmwareNoCustomField(t *testing.T) {
	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	s := newStore(t, f)
	fw := model.Change{Kind: "device", ObjectID: 7, Object: "SW-CENTRO-01", Field: model.FieldFirmware, To: "V200R019C10SPC500"}

	res, err := s.Apply(context.Background(), append(changes(), fw), model.Apply)
	require.NoError(t, err)
	assert.Len(t, res.Applied, 5)
	assert.JSONEq(t, `{"serial": "SN00000003", "custom_fields": {"librenms_id": 4, "firmware_version": "V200R019C10SPC500"}}`,
		string(f.patches["/api/dcim/devices/7/"]))

	res, err = s.Apply(context.Background(), []model.Change{{Kind: "device", ObjectID: 7, Field: model.FieldFirmware, To: ""}}, model.DryRun)
	require.NoError(t, err)
	assert.Empty(t, res.Planned, "vazio não apaga")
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

func TestApplyNaoApagaSerialELimpaComNull(t *testing.T) {
	f0 := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	empty := model.Change{Kind: "device", ObjectID: 1, Field: model.FieldSerial, From: "ABC", To: " "}
	res, err := newStore(t, f0).Apply(context.Background(), append(changes(), empty), model.Apply)
	require.NoError(t, err, "serial vazio não trava as outras mudanças")
	assert.Len(t, res.Applied, 4)
	assert.NotContains(t, f0.patches, "/api/dcim/devices/1/", "nada apagado")

	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	s := newStore(t, f)
	_, err = s.Apply(context.Background(), []model.Change{{Kind: "device", ObjectID: 3, Field: model.FieldNetdiscoIP, From: "192.0.2.1", To: ""}}, model.Apply)
	require.NoError(t, err)
	assert.JSONEq(t, `{"custom_fields": {"netdisco_ip": null}}`, string(f.patches["/api/dcim/devices/3/"]))
}

func TestApplyRecusaMudancasConflitantes(t *testing.T) {
	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	s := newStore(t, f)
	cs := []model.Change{
		{Kind: "device", ObjectID: 7, Object: "SW", Field: model.FieldSerial, To: "A"},
		{Kind: "device", ObjectID: 7, Object: "SW", Field: model.FieldSerial, To: "B"},
	}
	_, err := s.Apply(context.Background(), cs, model.Apply)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflitantes")
	assert.Zero(t, f.calls)
}

func TestR3_ApplyDuasVezesEnviaOMesmoPatch(t *testing.T) {
	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	s := newStore(t, f)
	_, err := s.Apply(context.Background(), changes(), model.Apply)
	require.NoError(t, err)
	first := map[string]string{}
	for k, v := range f.patches {
		first[k] = string(v)
	}
	_, err = s.Apply(context.Background(), changes(), model.Apply)
	require.NoError(t, err)
	for k, v := range f.patches {
		assert.JSONEq(t, first[k], string(v), "PATCH igual na segunda vez: %s", k)
	}
	assert.Len(t, f.patches, len(first), "nada a mais")
}

func TestR4_ApplyNuncaApagaNemSubstitui(t *testing.T) {
	var methods []string
	var mu sync.Mutex
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id": 1, "device_type": {}, "role": {}, "site": {}}`))
	})
	_, err := newStore(t, h).Apply(context.Background(), changes(), model.Apply)
	require.NoError(t, err)
	require.NotEmpty(t, methods)
	for _, m := range methods {
		assert.Equal(t, http.MethodPatch, m, "só PATCH: nunca DELETE nem PUT")
	}
}

func TestSnapshotScopeCanonicalizaAPontaRemotaDoCabo(t *testing.T) {
	s := newStore(t, &fakeNetBox{t: t})
	in, err := s.SnapshotScope(context.Background(), sources.Scope{Devices: []string{"RB-CENTRO-01"}})
	require.NoError(t, err)
	require.Len(t, in.Links, 1)
	full, err := s.Snapshot(context.Background())
	require.NoError(t, err)
	assert.Equal(t, full.Links, in.Links, "mesmo cabo, mesmos nomes, com ou sem escopo")
}

func TestApplyMudancaRepetidaContaUmaVez(t *testing.T) {
	f := &fakeNetBox{t: t, allowW: true, patches: map[string][]byte{}}
	c := changes()[0]
	res, err := newStore(t, f).Apply(context.Background(), []model.Change{c, c}, model.Apply)
	require.NoError(t, err)
	assert.Len(t, res.Applied, 1)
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
