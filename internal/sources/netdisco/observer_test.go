package netdisco

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

const (
	chave  = "chave-ficticia-do-netdisco"
	golden = "../../../testdata/netdisco/observation.golden.json"
)

var (
	limites = config.API{Concurrency: 2, Timeout: 5 * time.Second}
	agora   = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
)

func newObserver(t *testing.T, h http.Handler) *Observer {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, limites, Credentials{Token: config.NewSecret(chave)})
	require.NoError(t, err)
	o := NewObserver(c, 2, 10*time.Second, slog.New(slog.DiscardHandler))
	o.now = func() time.Time { return agora }
	return o
}

func fake() http.Handler {
	gin.SetMode(gin.TestMode)
	return fakes.NewNetdisco(os.DirFS("../../../testdata"))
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
	require.NoError(t, err, "rode go test ./internal/sources/netdisco -update e revise o diff")
	assert.JSONEq(t, string(want), string(got))
}

func TestObserveMapeiaDevicesEPlatforms(t *testing.T) {
	obs, err := newObserver(t, fake()).Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)

	assert.Equal(t, model.OriginNetdisco, obs.Source)
	assert.Equal(t, agora, obs.At)
	assert.Empty(t, obs.Failures)
	require.Len(t, obs.Devices, 3)
	platforms := map[string]bool{}
	for _, d := range obs.Devices {
		assert.True(t, d.MgmtIP.IsValid(), d.Name)
		assert.Equal(t, d.MgmtIP, d.IDs.NetdiscoIP)
		platforms[d.Platform] = true
	}
	assert.True(t, platforms[model.PlatformRouterOSv7], "MikroTik RouterOS 7")
	assert.True(t, platforms[model.PlatformHuaweiVRP], "Huawei")
	assert.True(t, platforms[model.PlatformZTEZXAN], "OLT ZTE C3xx")
}

func TestObserveMapeiaPortasEVLANs(t *testing.T) {
	obs, err := newObserver(t, fake()).Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)

	var huawei string
	for _, d := range obs.Devices {
		if d.Platform == model.PlatformHuaweiVRP {
			huawei = d.Name
		}
	}
	var trunkMember, tagged *model.Interface
	for i, it := range obs.Interfaces {
		if it.Device != huawei {
			continue
		}
		if it.Name == "100GE0/0/1" {
			trunkMember = &obs.Interfaces[i]
		}
		if tagged == nil && len(it.TaggedVLANs) > 0 {
			tagged = &obs.Interfaces[i]
		}
	}
	require.NotNil(t, trunkMember)
	assert.Equal(t, "Eth-Trunk1", trunkMember.Parent)
	assert.Equal(t, int64(100000), trunkMember.SpeedMbps)
	require.NotNil(t, trunkMember.OperUp)
	assert.True(t, *trunkMember.OperUp)
	require.NotNil(t, tagged, "alguma porta com VLAN tagged")
	assert.Equal(t, model.ModeTagged, tagged.Mode)

	assert.NotEmpty(t, obs.VLANs)
	assert.NotEmpty(t, obs.IPs)
	assert.NotEmpty(t, obs.Links, "vizinhos dos campos remote_*")
	for _, l := range obs.Links {
		assert.NotEmpty(t, l.A.Device)
		assert.NotEmpty(t, l.B.Device)
	}
}

func TestObserveEscopoPorNomeEIP(t *testing.T) {
	o := newObserver(t, fake())
	all, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	d := all.Devices[0]

	byName, err := o.Observe(context.Background(), sources.Scope{Devices: []string{d.Name}})
	require.NoError(t, err)
	require.Len(t, byName.Devices, 1)
	assert.Equal(t, d.Name, byName.Devices[0].Name)
	for _, it := range byName.Interfaces {
		assert.Equal(t, d.Name, it.Device)
	}

	byIP, err := o.Observe(context.Background(), sources.Scope{Devices: []string{d.MgmtIP.String()}})
	require.NoError(t, err)
	require.Len(t, byIP.Devices, 1)

	none, err := o.Observe(context.Background(), sources.Scope{Devices: []string{"NAO-EXISTE"}})
	require.NoError(t, err)
	assert.Empty(t, none.Devices)
}

func TestR11_FalhaNumDeviceNaoInterrompeOCiclo(t *testing.T) {
	inner := fake()
	var broken atomic.Value
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip, _ := broken.Load().(string); ip != "" && r.URL.Path == "/api/v1/object/device/"+ip+"/ports" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		inner.ServeHTTP(w, r)
	})
	o := newObserver(t, h)
	all, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	broken.Store(all.Devices[0].MgmtIP.String())

	obs, err := o.Observe(context.Background(), sources.Scope{})
	require.NoError(t, err)
	assert.Len(t, obs.Devices, 2)
	require.Len(t, obs.Failures, 1)
	assert.Equal(t, all.Devices[0].Name, obs.Failures[0].Device)
	assert.Contains(t, obs.Failures[0].Error, "HTTP 500")
}

func TestListarDevicesFalhandoEErroDaFonte(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	_, err := newObserver(t, h).Observe(context.Background(), sources.Scope{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 401")
	assert.NotContains(t, err.Error(), chave)
}

func TestR12_PrazoPorDevice(t *testing.T) {
	inner := fake()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/search/device" {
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

func TestAutenticaComAChaveSemPrefixo(t *testing.T) {
	var got string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, err := NewClient(srv.URL, limites, Credentials{Token: config.NewSecret(chave)})
	require.NoError(t, err)
	require.NoError(t, c.Ping(context.Background()))
	assert.Equal(t, chave, got)
}

func TestConversoes(t *testing.T) {
	assert.Equal(t, int64(100000), speedMbps("100 Gbps"))
	assert.Equal(t, int64(1000), speedMbps("1 Gbps"))
	assert.Equal(t, int64(10), speedMbps("10 Mbps"))
	assert.Equal(t, int64(2500), speedMbps("2.5 Gbps"))
	assert.Equal(t, int64(0), speedMbps("auto"))
	assert.Empty(t, description(Port{Port: "ether1", Name: "ether1"}), "descrição que só repete o nome")
	assert.Equal(t, "uplink", description(Port{Port: "ether1", Name: " uplink "}))
	p, ok := prefix("192.0.2.5", "192.0.2.0/24")
	require.True(t, ok)
	assert.Equal(t, "192.0.2.5/24", p.String())
	p, ok = prefix("192.0.2.5", "")
	require.True(t, ok)
	assert.Equal(t, "192.0.2.5/32", p.String())
	_, ok = prefix("127.0.0.1", "127.0.0.0/8")
	assert.False(t, ok, "loopback")
}

func TestListaDeDevices404EErroDaFonte(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	_, err := newObserver(t, h).Observe(context.Background(), sources.Scope{})
	require.Error(t, err, "URL base errada não pode parecer fonte vazia")
}

func TestDevicesRepetidosEntrePaginasViramUm(t *testing.T) {
	ds := dedupeByIP([]DeviceSummary{{IP: "192.0.2.1"}, {IP: "192.0.2.2"}, {IP: "192.0.2.1"}, {IP: ""}})
	assert.Equal(t, []DeviceSummary{{IP: "192.0.2.1"}, {IP: "192.0.2.2"}}, ds)
}

func TestDeviceMACCanonico(t *testing.T) {
	for in, want := range map[string]string{
		"02:00:00:00:00:14": "02:00:00:00:00:14",
		"02-00-00-AB-CD-EF": "02:00:00:ab:cd:ef",
		" 0200.00ab.cdef ":  "02:00:00:ab:cd:ef",
		"":                  "",
		"null":              "",
		"não é mac":         "",
	} {
		assert.Equal(t, want, deviceMAC(in), in)
	}
}

func TestNeighborGuardaChassisEIP(t *testing.T) {
	names := map[string]string{"192.0.2.2": "SW-02"}
	// Vizinho desconhecido: nome LLDP como device; IP, MAC do chassi
	// (canônico) e DNS como identificadores para a mescla.
	l, ok := neighbor("SW-01", "GE0/0/1", Port{RemoteIP: "10.0.100.3", RemotePort: "xgei_1/20/1",
		RemoteID: "02-00-00-00-00-33", RemoteDNS: "olt-01.inet"}, names, nil)
	require.True(t, ok)
	assert.Equal(t, "olt-01.inet", l.B.Device)
	assert.Equal(t, []string{"10.0.100.3", "02:00:00:00:00:33", "olt-01.inet"}, l.RemoteIDs)

	// Vizinho conhecido pelo IP: nada a resolver depois.
	l, ok = neighbor("SW-01", "GE0/0/2", Port{RemoteIP: "192.0.2.2", RemotePort: "GE0/0/9", RemoteID: "02:00:00:00:00:02"}, names, nil)
	require.True(t, ok)
	assert.Equal(t, "SW-02", l.B.Device)
	assert.Empty(t, l.RemoteIDs)
}

func TestNeighborSoComMACDoChassi(t *testing.T) {
	// OLT que não anuncia endereço de gerência: o MAC ainda identifica.
	l, ok := neighbor("SW-01", "GE0/0/3", Port{RemoteID: "02-00-00-00-00-33"}, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "02:00:00:00:00:33", l.B.Device)
	assert.Equal(t, []string{"02:00:00:00:00:33"}, l.RemoteIDs)

	_, ok = neighbor("SW-01", "GE0/0/4", Port{RemoteID: "não é mac"}, nil, nil)
	assert.False(t, ok, "sem IP, porta nem MAC: não há enlace")
}
