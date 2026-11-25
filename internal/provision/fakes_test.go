package provision

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/fakes"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/librenms"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netdisco"
)

// O provisionamento inteiro, com os clientes reais do LibreNMS e do
// Netdisco, contra os fakes (os mesmos do ambiente local), em apply. O
// NetBox e o banco são o fakeWorld.

type fakesEnv struct {
	libre, nd *httptest.Server
	svc       *Service
	w         *fakeWorld
}

func newFakesEnv(t *testing.T, mode model.Mode) fakesEnv {
	t.Helper()
	fixtures := os.DirFS("../../testdata")
	libre := httptest.NewServer(fakes.NewLibreNMS(fixtures))
	nd := httptest.NewServer(fakes.NewNetdisco(fixtures))
	t.Cleanup(libre.Close)
	t.Cleanup(nd.Close)
	api := config.API{Concurrency: 2, Timeout: 5 * time.Second}
	lc, err := librenms.NewClient(libre.URL, api, config.NewSecret("tok"))
	require.NoError(t, err)
	nc, err := netdisco.NewClient(nd.URL, api, netdisco.Credentials{Token: config.NewSecret("chave")})
	require.NoError(t, err)
	w := newWorld(t, mode)
	svc := w.service()
	svc.Monitor = LibreNMSRegistry{C: lc}
	svc.Topology = NetdiscoRegistry{C: nc}
	svc.Log = slog.New(slog.DiscardHandler)
	return fakesEnv{libre: libre, nd: nd, svc: svc, w: w}
}

func writes(t *testing.T, srv *httptest.Server) []fakes.Write {
	t.Helper()
	resp, err := http.Get(srv.URL + fakes.WritesPath) //nolint:noctx // teste local
	require.NoError(t, err)
	defer resp.Body.Close()
	var out struct {
		Writes []fakes.Write `json:"writes"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out.Writes
}

func TestProvisionamentoContraOsFakes(t *testing.T) {
	e := newFakesEnv(t, model.Apply)
	d := deviceOK()
	d.MgmtIP = netip.MustParseAddr("192.0.2.200") // fora dos fixtures
	e.w.devices[42] = d

	out, err := e.svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.Provisioned)
	lw, nw := writes(t, e.libre), writes(t, e.nd)
	require.Len(t, lw, 1)
	assert.Equal(t, "/api/v0/devices", lw[0].Path)
	assert.Equal(t, "[segredo]", lw[0].Body.(map[string]any)["community"], "o fake não guarda a community")
	require.Len(t, nw, 1)
	assert.Equal(t, "/api/v1/queue/jobs", nw[0].Path)
	assert.Equal(t, 9001, e.w.nbIDs[42].LibreNMS, "device_id do fake gravado no NetBox")

	// De novo: o LibreNMS já tem o device (achado pelo librenms_id); o
	// Netdisco ainda não descobriu (o fake não descobre) e recebe outro
	// discover, que é inofensivo.
	_, err = e.svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Len(t, writes(t, e.libre), 1, "sem cadastro repetido (R3)")

	// Decommissioning: desativa; a remoção, depois da carência, apaga.
	e.w.devices[42].Status = StatusDecommissioning
	out, err = e.svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.ScheduleRemoval)
	lw = writes(t, e.libre)
	require.Len(t, lw, 2)
	assert.Equal(t, http.MethodPatch, lw[1].Method)
	e.w.clock = e.w.clock.Add(7 * 24 * time.Hour)
	remove(t, e.svc, 42, nil)
	lw = writes(t, e.libre)
	require.Len(t, lw, 3)
	assert.Equal(t, http.MethodDelete, lw[2].Method)
}

func TestR2_DryRunContraOsFakesNaoGrava(t *testing.T) {
	e := newFakesEnv(t, model.DryRun)
	d := deviceOK()
	d.MgmtIP = netip.MustParseAddr("192.0.2.200")
	e.w.devices[42] = d
	_, err := e.svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Empty(t, writes(t, e.libre))
	assert.Empty(t, writes(t, e.nd))
}

func TestDeviceJaMonitoradoNosFakesNaoRecadastra(t *testing.T) {
	e := newFakesEnv(t, model.Apply)
	d := deviceOK()
	d.MgmtIP = netip.MustParseAddr("198.51.100.1") // sw-huawei nos dois fixtures
	e.w.devices[42] = d
	_, err := e.svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Empty(t, writes(t, e.libre))
	assert.Empty(t, writes(t, e.nd))
	assert.Equal(t, 4, e.w.nbIDs[42].LibreNMS, "só aprende o vínculo")
}

func TestRemovePendingPelaFilaDoNetdisco(t *testing.T) {
	e := newFakesEnv(t, model.Apply)
	ip := netip.MustParseAddr("198.51.100.1")
	reg := e.svc.Topology
	pending, err := reg.RemovePending(t.Context(), ip)
	require.NoError(t, err)
	assert.False(t, pending, "sem delete na fila")
	require.NoError(t, reg.Remove(t.Context(), ip, model.Apply))
	pending, err = reg.RemovePending(t.Context(), ip)
	require.NoError(t, err)
	assert.True(t, pending, "o fake deixa o job queued")
}
