package librenms

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/fakes"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

const (
	token  = "token-ficticio-do-librenms"
	golden = "../../../testdata/librenms/observation.golden.json"
)

var (
	limites = config.API{Concurrency: 2, Timeout: 5 * time.Second}
	agora   = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
)

func newObserver(t *testing.T, h http.Handler) *Observer {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, limites, config.NewSecret(token))
	require.NoError(t, err)
	o := NewObserver(c, 2, 10*time.Second, slog.New(slog.DiscardHandler))
	o.now = func() time.Time { return agora }
	return o
}

func fake() http.Handler {
	gin.SetMode(gin.TestMode)
	return fakes.NewLibreNMS(os.DirFS("../../../testdata"))
}

func TestObserveFixturesGolden(t *testing.T) {
	obs, err := newObserver(t, fake()).Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)

	got, err := json.MarshalIndent(obs, "", "  ")
	require.NoError(t, err)
	got = append(got, '\n')
	if *update {
		require.NoError(t, os.WriteFile(golden, got, 0o600))
	}
	want, err := os.ReadFile(filepath.Clean(golden))
	require.NoError(t, err, "rode go test ./internal/sources/librenms -update e revise o diff")
	assert.JSONEq(t, string(want), string(got))
}

func TestObserveMapeiaDevicesEPlatforms(t *testing.T) {
	obs, err := newObserver(t, fake()).Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)

	assert.Equal(t, model.OriginLibreNMS, obs.Source)
	assert.Empty(t, obs.Failures)
	require.Len(t, obs.Devices, 3)
	platforms := map[string]model.Device{}
	for _, d := range obs.Devices {
		assert.True(t, d.MgmtIP.IsValid(), d.Name)
		assert.Positive(t, d.IDs.LibreNMS, d.Name)
		platforms[d.Platform] = d
	}
	require.Contains(t, platforms, model.PlatformHuaweiVRP)
	require.Contains(t, platforms, model.PlatformDatacomDmOS)
	require.Contains(t, platforms, model.PlatformZTEZXAN)
	assert.NotEmpty(t, platforms[model.PlatformHuaweiVRP].Serial, "serial do chassi vem do inventário")
}

func TestObserveMapeiaPortasVLANsEEnlaces(t *testing.T) {
	obs, err := newObserver(t, fake()).Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)

	var withVLANs, withMAC, up int
	for _, it := range obs.Interfaces {
		if len(it.TaggedVLANs) > 0 || it.NativeVLAN != nil {
			withVLANs++
		}
		if it.MAC != "" {
			assert.Regexp(t, `^02:00:00:[0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}$`, it.MAC)
			withMAC++
		}
		if it.OperUp != nil && *it.OperUp {
			up++
		}
		assert.NotEmpty(t, it.Name)
	}
	assert.Positive(t, withVLANs, "Huawei traz VLAN por porta")
	assert.Positive(t, withMAC)
	assert.Positive(t, up)

	require.NotEmpty(t, obs.Links, "enlaces LLDP do Datacom")
	for _, l := range obs.Links {
		assert.Equal(t, model.LinkLLDP, l.Source)
		assert.NotEmpty(t, l.A.Interface)
	}
	assert.NotEmpty(t, obs.VLANs)
	assert.NotEmpty(t, obs.IPs)
}

func TestObserveEscopoPorNome(t *testing.T) {
	o := newObserver(t, fake())
	all, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	name := all.Devices[1].Name

	one, err := o.Observe(context.Background(), sources.Scope{Devices: []string{strings.ToLower(name)}})
	require.NoError(t, err)
	require.Len(t, one.Devices, 1)
	assert.Equal(t, name, one.Devices[0].Name)
}

func TestR11_FalhaNumDeviceNaoInterrompeOCiclo(t *testing.T) {
	inner := fake()
	var broken atomic.Int64
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := broken.Load(); id > 0 && strings.HasPrefix(r.URL.Path, "/api/v0/devices/"+itoa(id)+"/vlans") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"status": "error", "message": "falha simulada"}`))
			return
		}
		inner.ServeHTTP(w, r)
	})
	o := newObserver(t, h)
	all, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	broken.Store(int64(all.Devices[0].IDs.LibreNMS))

	obs, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	assert.Len(t, obs.Devices, 2)
	require.Len(t, obs.Failures, 1)
	assert.Equal(t, all.Devices[0].Name, obs.Failures[0].Device)
	assert.Contains(t, obs.Failures[0].Error, "falha simulada")
}

func itoa(i int64) string { return strconv.FormatInt(i, 10) }

func TestR10_TokenNaoVazaEmErro(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message": "Unauthenticated."}`))
	})
	_, err := newObserver(t, h).Observe(context.Background(), sources.Scope{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 401: Unauthenticated.")
	assert.NotContains(t, err.Error(), token)
}

func TestR12_PrazoPorDevice(t *testing.T) {
	inner := fake()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v0/devices" {
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
				return
			}
		}
		inner.ServeHTTP(w, r)
	})
	o := newObserver(t, h)
	o.perDevice = 50 * time.Millisecond
	start := time.Now()
	obs, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	assert.Len(t, obs.Failures, 3)
	assert.Less(t, time.Since(start), 1500*time.Millisecond)
}

func TestConversoes(t *testing.T) {
	assert.Equal(t, "02:00:00:00:00:14", formatMAC("020000000014"))
	assert.Equal(t, "02:00:00:00:00:14", formatMAC("02:00:00:00:00:14"))
	assert.Empty(t, formatMAC(""))
	assert.Empty(t, formatMAC("xyz"))
	assert.Equal(t, model.LinkCDP, linkSource("CDP"))
	assert.Equal(t, model.LinkSource(""), linkSource("fdp"))
	p, ok := address(Address{IPv4: "192.0.2.1", IPv4Len: 30})
	require.True(t, ok)
	assert.Equal(t, "192.0.2.1/30", p.String())
	p, ok = address(Address{IPv6Comp: "2001:db8::1", IPv6Len: 64})
	require.True(t, ok)
	assert.Equal(t, "2001:db8::1/64", p.String())
	_, ok = address(Address{IPv4: "192.0.2.1"})
	assert.False(t, ok, "sem prefixo")
	_, ok = address(Address{IPv4: "127.0.0.1", IPv4Len: 8})
	assert.False(t, ok, "loopback")
	v, ok := nativeVLAN([]uint16{3010, 1}, 3010)
	assert.True(t, ok)
	assert.Equal(t, uint16(3010), v, "a que bate com o PVID")
	v, _ = nativeVLAN([]uint16{30, 10}, 0)
	assert.Equal(t, uint16(10), v, "sem PVID, a menor")
	_, ok = nativeVLAN(nil, 5)
	assert.False(t, ok)
	assert.Equal(t, "SN1", chassisSerial([]Inventory{{Class: "module", Serial: "X"}, {Class: "chassis", Serial: "SN1"}}))
	assert.Empty(t, description(Port{IfName: "ether1", IfAlias: "ether1"}))
	assert.Equal(t, "uplink", description(Port{IfName: "ether1", IfAlias: " uplink "}))
}

func TestPortStackAgregacaoESubinterface(t *testing.T) {
	names := map[int64]string{1: "Eth-Trunk1", 2: "GigabitEthernet0/0/1", 3: "GigabitEthernet0/0/2",
		4: "GigabitEthernet0/0/1.100", 5: "GigabitEthernet0/0/1.200"}
	got := stackParents([]StackMapping{
		{HighPortID: 1, LowPortID: 2}, {HighPortID: 1, LowPortID: 3}, // membros do Eth-Trunk
		{HighPortID: 4, LowPortID: 2}, {HighPortID: 5, LowPortID: 2}, // subinterfaces sobre a física
	}, names)
	assert.Equal(t, map[int64]string{
		2: "Eth-Trunk1", 3: "Eth-Trunk1",
		4: "GigabitEthernet0/0/1", 5: "GigabitEthernet0/0/1",
	}, got)
}

func TestDeviceDesativadoNaoEObservado(t *testing.T) {
	inner := fake()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v0/devices" {
			inner.ServeHTTP(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status": "ok", "devices": [{"device_id": 99, "sysName": "DESLIGADO", "ip": "192.0.2.99", "disabled": 1}]}`))
	})
	obs, err := newObserver(t, h).Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	assert.Empty(t, obs.Devices)
	assert.Empty(t, obs.Failures, "nem é consultado")
}

func TestListaDeDevices404EErroDaFonte(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	_, err := newObserver(t, h).Observe(context.Background(), sources.Scope{})
	require.Error(t, err, "URL base errada não pode parecer fonte vazia")
}

func TestEnlaceSemCampoActiveNaoEDescartado(t *testing.T) {
	var l Link
	require.NoError(t, json.Unmarshal([]byte(`{"local_port_id": 1, "remote_hostname": "SW-02", "remote_port": "ge1"}`), &l))
	assert.Nil(t, l.Active)
	obs := &model.Observation{}
	convert(obs, deviceData{dev: Device{ID: 1, SysName: "SW-01"}, ports: []Port{{ID: 1, IfName: "ge0"}}, links: []Link{l}},
		map[int64]string{1: "SW-01"}, map[int64]string{})
	require.Len(t, obs.Links, 1)
	inactive := httpapi.Bool(false)
	l.Active = &inactive
	obs = &model.Observation{}
	convert(obs, deviceData{dev: Device{ID: 1, SysName: "SW-01"}, ports: []Port{{ID: 1, IfName: "ge0"}}, links: []Link{l}},
		map[int64]string{1: "SW-01"}, map[int64]string{})
	assert.Empty(t, obs.Links, "active: 0 é descartado")
}

func TestDeviceDesativadoPedidoPeloNomeViraAviso(t *testing.T) {
	inner := fake()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v0/devices" {
			inner.ServeHTTP(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status": "ok", "devices": [{"device_id": 99, "sysName": "DESLIGADO", "ip": "192.0.2.99", "disabled": 1}]}`))
	})
	obs, err := newObserver(t, h).Observe(context.Background(), sources.Scope{Devices: []string{"desligado"}})
	require.NoError(t, err)
	require.Len(t, obs.Failures, 1)
	assert.Contains(t, obs.Failures[0].Error, "desativado")
}
