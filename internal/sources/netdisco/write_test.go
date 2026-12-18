package netdisco

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

type fakeFila struct {
	mu    sync.Mutex
	known map[string]bool
	// alias: IP de interface → IPs canônicos dos devices que o têm
	// (search/device?ip=).
	alias map[string][]string
	posts [][]Job
	auths []string
}

func (f *fakeFila) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/queue/jobs":
		var jobs []Job
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &jobs)
		f.posts = append(f.posts, jobs)
		_, _ = w.Write([]byte(`{}`))
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/queue/jobs":
		_, _ = w.Write([]byte(`[{"job":7,"action":"discover","device":"` + r.URL.Query().Get("device") + `","status":"done","log":"ok"}]`))
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/search/device":
		out := []map[string]string{}
		for _, c := range f.alias[r.URL.Query().Get("ip")] {
			out = append(out, map[string]string{"ip": c, "name": "dev-" + c})
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/ports"):
		_, _ = w.Write([]byte(`[{"port":"gei_1/1/1"},{"port":"gei_1/1/2"}]`))
	case r.Method == http.MethodGet && len(r.URL.Path) > len("/api/v1/object/device/"):
		ip := r.URL.Path[len("/api/v1/object/device/"):]
		if !f.known[ip] {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Bad Device"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ip":"` + ip + `"}`))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func clienteFila(t *testing.T, f *fakeFila) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, config.API{Concurrency: 2, Timeout: 5 * time.Second}, Credentials{Token: config.NewSecret("chave-fixa")})
	require.NoError(t, err)
	return c
}

func TestR2_TopologyRegistryDryRunNaoGrava(t *testing.T) {
	f := &fakeFila{}
	c := clienteFila(t, f)
	ip := netip.MustParseAddr("192.0.2.10")
	require.NoError(t, c.QueueJob(t.Context(), ActionDiscover, ip, model.DryRun))
	require.NoError(t, c.QueueJob(t.Context(), ActionDelete, ip, model.DryRun))
	assert.Empty(t, f.posts)
	assert.Empty(t, f.auths, "nem a chave é usada")
}

func TestQueueJobPedeDescobertaERemocao(t *testing.T) {
	f := &fakeFila{}
	c := clienteFila(t, f)
	ip := netip.MustParseAddr("::ffff:192.0.2.10")
	require.NoError(t, c.QueueJob(t.Context(), ActionDiscover, ip, model.Apply))
	require.NoError(t, c.QueueJob(t.Context(), ActionDelete, ip, model.Apply))
	assert.Equal(t, [][]Job{{{Action: "discover", Device: "192.0.2.10"}}, {{Action: "delete", Device: "192.0.2.10"}}}, f.posts)
	assert.Equal(t, "chave-fixa", f.auths[0])
	require.Error(t, c.QueueJob(t.Context(), ActionDiscover, netip.Addr{}, model.Apply))
}

func TestKnownEJobs(t *testing.T) {
	f := &fakeFila{known: map[string]bool{"192.0.2.10": true}}
	c := clienteFila(t, f)
	ok, err := c.Known(t.Context(), netip.MustParseAddr("192.0.2.10"))
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = c.Known(t.Context(), netip.MustParseAddr("192.0.2.11"))
	require.NoError(t, err)
	assert.False(t, ok, "404 é não conhecido")

	jobs, err := c.Jobs(t.Context(), ActionDiscover, netip.MustParseAddr("192.0.2.10"), 5)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, "done", string(jobs[0].Status))
}

func TestQueueJobRenovaAChaveDoLogin(t *testing.T) {
	n := &netdiscoLogin{validFor: 1}
	c := loginClient(t, n, senha)
	ip := netip.MustParseAddr("192.0.2.10")
	require.NoError(t, c.Ping(t.Context()))
	c.auth.(*loginKey).now = func() time.Time { return time.Now().Add(renewInterval) }
	require.NoError(t, c.QueueJob(t.Context(), ActionDiscover, ip, model.Apply), "chave expirada: renova e grava")
	assert.Equal(t, int64(2), n.logins.Load())
}

// Verificação severa (ADR 0010): um IP que o Netdisco conhece só como
// alias de outro device devolve o IP canônico dele, para o Palantir não
// pedir discover para sempre; IP em dois devices é erro, não escolha.
func TestR0_CanonicalAchaPeloAlias(t *testing.T) {
	f := &fakeFila{known: map[string]bool{"10.0.0.1": true}, alias: map[string][]string{
		"10.9.9.9": {"10.0.0.1"}, "10.8.8.8": {"10.0.0.1", "10.0.0.2"},
	}}
	c := clienteFila(t, f)

	canon, name, err := c.Canonical(t.Context(), netip.MustParseAddr("10.0.0.1"))
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.1", canon.String(), "IP canônico direto")
	assert.Empty(t, name)

	canon, name, err = c.Canonical(t.Context(), netip.MustParseAddr("10.9.9.9"))
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.1", canon.String(), "alias leva ao IP canônico")
	assert.Equal(t, "dev-10.0.0.1", name)

	canon, _, err = c.Canonical(t.Context(), netip.MustParseAddr("10.7.7.7"))
	require.NoError(t, err)
	assert.False(t, canon.IsValid(), "nenhum device com o IP")

	_, _, err = c.Canonical(t.Context(), netip.MustParseAddr("10.8.8.8"))
	require.Error(t, err, "IP em dois devices: o Palantir não escolhe")

	n, err := c.PortCount(t.Context(), netip.MustParseAddr("10.0.0.1"))
	require.NoError(t, err)
	assert.Equal(t, 2, n)
}
