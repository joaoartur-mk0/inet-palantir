package librenms

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

const comunidade = "comunidade-que-nunca-pode-vazar"

type escrita struct {
	method, path string
	body         map[string]any
}

// fakeEscrita responde às rotas do MonitorRegistry e registra as
// gravações. byHost: hostname ou device_id -> device_id.
type fakeEscrita struct {
	mu      sync.Mutex
	byHost  map[string]int
	byIPv4  map[string]int
	writes  []escrita
	addResp func(w http.ResponseWriter)
}

func (f *fakeEscrita) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	host := strings.TrimPrefix(r.URL.Path, "/api/v0/devices/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v0/devices":
		id, ok := f.byIPv4[r.URL.Query().Get("query")]
		if r.URL.Query().Get("type") != "ipv4" || !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":"error","message":"No devices found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","count":1,"devices":[{"device_id":"` + strconv.Itoa(id) + `","ip":"` + r.URL.Query().Get("query") + `","disabled":"0"}]}`))
	case r.Method == http.MethodGet:
		id, ok := f.byHost[host]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":"error","message":"Device ` + host + ` does not exist"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","devices":[{"device_id":` + strconv.Itoa(id) + `,"disabled":1}]}`))
	default:
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.writes = append(f.writes, escrita{r.Method, r.URL.Path, body})
		if r.Method == http.MethodPost && f.addResp != nil {
			f.addResp(w)
			return
		}
		switch r.Method {
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"status":"ok","message":"Device 192.0.2.10 (57) has been added successfully","devices":[{"device_id":"57"}]}`))
		case http.MethodPatch:
			_, _ = w.Write([]byte(`[{"status":"ok","message":"Device disabled has been updated"}]`))
		case http.MethodDelete:
			if _, ok := f.byHost[host]; !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"status":"error","message":"Device does not exist"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","message":"Removed device"}`))
		}
	}
}

func clienteEscrita(t *testing.T, f *fakeEscrita) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, config.API{Concurrency: 2, Timeout: 5 * time.Second}, config.NewSecret("tok"))
	require.NoError(t, err)
	return c
}

var (
	snmp   = config.SNMPCredential{Version: "v2c", Community: config.NewSecret(comunidade)}
	device = model.Device{Name: "SW-TESTE-01", Site: "POP-CENTRO", MgmtIP: netip.MustParseAddr("192.0.2.10")}
)

func TestR2_MonitorRegistryDryRunNaoGrava(t *testing.T) {
	f := &fakeEscrita{byHost: map[string]int{"57": 57}}
	c := clienteEscrita(t, f)
	id, err := c.AddDevice(t.Context(), device, snmp, model.DryRun)
	require.NoError(t, err)
	assert.Zero(t, id)
	require.NoError(t, c.SetDisabled(t.Context(), 57, true, model.DryRun))
	require.NoError(t, c.DeleteDevice(t.Context(), 57, model.DryRun))
	assert.Empty(t, f.writes)
}

func TestAddDeviceSemForceAdd(t *testing.T) {
	f := &fakeEscrita{}
	c := clienteEscrita(t, f)
	id, err := c.AddDevice(t.Context(), device, snmp, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, 57, id)
	require.Len(t, f.writes, 1)
	w := f.writes[0]
	assert.Equal(t, "/api/v0/devices", w.path)
	assert.Equal(t, map[string]any{"hostname": "192.0.2.10", "snmpver": "v2c", "community": comunidade,
		"display_template": "SW-TESTE-01", "location": "POP-CENTRO", "override_sysLocation": true}, w.body)
	assert.NotContains(t, w.body, "force_add")
}

func TestR10_AddDeviceRecusadoNaoMostraACommunity(t *testing.T) {
	f := &fakeEscrita{addResp: func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"status":"error","message":"Could not connect to 192.0.2.10 with community ` + comunidade + `"}`))
	}}
	c := clienteEscrita(t, f)
	_, err := c.AddDevice(t.Context(), device, snmp, model.Apply)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Could not connect")
	assert.NotContains(t, err.Error(), comunidade)
}

func TestAddDeviceRecusaSNMPv3(t *testing.T) {
	c := clienteEscrita(t, &fakeEscrita{})
	_, err := c.AddDevice(t.Context(), device, config.SNMPCredential{Version: "v3", Community: config.NewSecret("x")}, model.Apply)
	require.ErrorIs(t, err, ErrSNMPVersion)
}

func TestDesativarERemover(t *testing.T) {
	f := &fakeEscrita{byHost: map[string]int{"57": 57}}
	c := clienteEscrita(t, f)
	require.NoError(t, c.SetDisabled(t.Context(), 57, true, model.Apply))
	require.NoError(t, c.SetDisabled(t.Context(), 57, false, model.Apply))
	require.NoError(t, c.DeleteDevice(t.Context(), 57, model.Apply))
	require.NoError(t, c.DeleteDevice(t.Context(), 99, model.Apply), "já removido não é erro (R3)")
	require.Len(t, f.writes, 4)
	assert.Equal(t, escrita{http.MethodPatch, "/api/v0/devices/57", map[string]any{"field": "disabled", "data": float64(1)}}, f.writes[0])
	assert.Equal(t, float64(0), f.writes[1].body["data"])
	assert.Equal(t, http.MethodDelete, f.writes[2].method)
}

func TestLookupPorIDPorHostnameEPorIP(t *testing.T) {
	f := &fakeEscrita{byHost: map[string]int{"57": 57, "192.0.2.10": 57}, byIPv4: map[string]int{"192.0.2.20": 60}}
	c := clienteEscrita(t, f)
	d, err := c.DeviceByID(t.Context(), 57)
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.True(t, bool(d.Disabled))

	d, err = c.DeviceByIP(t.Context(), netip.MustParseAddr("192.0.2.10"))
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, 57, int(d.ID))

	d, err = c.DeviceByIP(t.Context(), netip.MustParseAddr("192.0.2.20"))
	require.NoError(t, err, "cadastrado com outro hostname: acha pelo IP da interface")
	require.NotNil(t, d)
	assert.Equal(t, 60, int(d.ID))

	d, err = c.DeviceByIP(t.Context(), netip.MustParseAddr("192.0.2.99"))
	require.NoError(t, err)
	assert.Nil(t, d)
	d, err = c.DeviceByID(t.Context(), 99)
	require.NoError(t, err)
	assert.Nil(t, d)
	assert.Empty(t, f.writes, "leitura não grava")
}

func TestDeviceByIPRecusaIPDeInterfaceDeOutroDevice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v0/devices" {
			// O IP está numa interface de um roteador cujo IP de gerência é outro.
			_, _ = w.Write([]byte(`{"status":"ok","count":1,"devices":[{"device_id":"70","ip":"203.0.113.1"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":"error","message":"Device does not exist"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, config.API{Concurrency: 1, Timeout: 5 * time.Second}, config.NewSecret("tok"))
	require.NoError(t, err)
	d, err := c.DeviceByIP(t.Context(), netip.MustParseAddr("192.0.2.30"))
	require.NoError(t, err)
	assert.Nil(t, d, "nunca vira alvo de desativação ou remoção")
}

func TestAddDeviceSo500ComRecusaConhecidaEDefinitivo(t *testing.T) {
	for msg, recusa := range map[string]bool{
		"Could not ping 192.0.2.10":                   true,
		"Already have device 192.0.2.10":              true,
		"SQLSTATE[HY000] [2002] Connection refused":   false,
		"Could not connect to 192.0.2.10, check snmp": true,
	} {
		f := &fakeEscrita{addResp: func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusInternalServerError)
			b, _ := json.Marshal(map[string]string{"status": "error", "message": msg})
			_, _ = w.Write(b)
		}}
		_, err := clienteEscrita(t, f).AddDevice(t.Context(), device, snmp, model.Apply)
		require.Error(t, err)
		assert.Equal(t, recusa, errors.Is(err, ErrRejected), msg)
	}
}

func TestR10_RecusaComCommunityContinuaRecusa(t *testing.T) {
	f := &fakeEscrita{addResp: func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","message":"Could not connect with community ` + comunidade + `"}`))
	}}
	_, err := clienteEscrita(t, f).AddDevice(t.Context(), device, snmp, model.Apply)
	require.ErrorIs(t, err, ErrRejected)
	assert.NotContains(t, err.Error(), comunidade)
}

func TestDeviceByIPMesmoDeviceEmDuasLinhasNaoEAmbiguo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v0/devices" {
			_, _ = w.Write([]byte(`{"status":"ok","count":2,"devices":[{"device_id":"70","ip":"192.0.2.30"},{"device_id":"70","ip":"192.0.2.30"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":"error","message":"Device does not exist"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, config.API{Concurrency: 1, Timeout: 5 * time.Second}, config.NewSecret("tok"))
	require.NoError(t, err)
	d, err := c.DeviceByIP(t.Context(), netip.MustParseAddr("192.0.2.30"))
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, 70, int(d.ID))
}
