package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

const segredo = "token-ficticio-que-nunca-pode-vazar"

var limites = config.API{Concurrency: 2, Timeout: 5 * time.Second}

func bearer(r *http.Request) { r.Header.Set("Authorization", "Bearer "+segredo) }

func TestGetDecodificaEAutentica(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+segredo, r.Header.Get("Authorization"))
		assert.Equal(t, "/base/api/v0/devices/1/ports", r.URL.EscapedPath())
		assert.Equal(t, "vlans", r.URL.Query().Get("with"))
		_, _ = w.Write([]byte(`{"ok": 1}`))
	}))
	defer srv.Close()

	c, err := New("teste", srv.URL+"/base/", limites, bearer)
	require.NoError(t, err)
	var out struct{ OK int }
	require.NoError(t, c.Get(context.Background(), Path("api", "v0", "devices", "1", "ports"), url.Values{"with": {"vlans"}}, &out))
	assert.Equal(t, 1, out.OK)
}

func TestPathEscapaSegmentos(t *testing.T) {
	assert.Equal(t, "/api/v1/object/device/192.0.2.1/port/GigabitEthernet0%2F0%2F1", Path("api", "v1", "object", "device", "192.0.2.1", "port", "GigabitEthernet0/0/1"))
}

func TestStatusErrorENotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status": "error", "message": "No links found"}`))
	}))
	defer srv.Close()

	c, err := New("librenms", srv.URL, limites, bearer)
	require.NoError(t, err)
	err = c.Get(context.Background(), "/api/v0/devices/1/links", nil, &struct{}{})
	require.Error(t, err)
	assert.True(t, IsNotFound(err))
	assert.Equal(t, "librenms: GET /api/v0/devices/1/links: HTTP 404: No links found", err.Error())
}

func TestR10_TokenNuncaApareceNoErro(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message": "Unauthenticated."}`))
		case "/lento":
			time.Sleep(300 * time.Millisecond)
		default:
			_, _ = w.Write([]byte(`não é json`))
		}
	}))
	defer srv.Close()

	c, err := New("teste", srv.URL, config.API{Concurrency: 1, Timeout: 100 * time.Millisecond}, bearer)
	require.NoError(t, err)
	for _, p := range []string{"/401", "/lento", "/invalido"} {
		err := c.Get(context.Background(), p, nil, &struct{}{})
		require.Error(t, err, p)
		assert.NotContains(t, err.Error(), segredo, p)
	}
	_, err = New("teste", "http://usuario:"+segredo+"@exemplo", limites, nil)
	if err != nil {
		assert.NotContains(t, err.Error(), segredo)
	}
}

func TestR12_TimeoutPorRequisicao(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	c, err := New("teste", srv.URL, config.API{Concurrency: 1, Timeout: 50 * time.Millisecond}, nil)
	require.NoError(t, err)
	start := time.Now()
	err = c.Get(context.Background(), "/", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeout")
	assert.Less(t, time.Since(start), time.Second)
}

func TestR12_ConcorrenciaLimitada(t *testing.T) {
	var atual, maximo atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := atual.Add(1)
		defer atual.Add(-1)
		for {
			m := maximo.Load()
			if n <= m || maximo.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c, err := New("teste", srv.URL, config.API{Concurrency: 2, Timeout: 5 * time.Second}, nil)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { assert.NoError(t, c.Get(context.Background(), "/", nil, &struct{}{})) })
	}
	wg.Wait()
	assert.LessOrEqual(t, maximo.Load(), int32(2))
	assert.Positive(t, maximo.Load())
}

func TestRecusaSemLimitesOuURLInvalida(t *testing.T) {
	_, err := New("teste", "http://exemplo", config.API{}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "R12")
	_, err = New("teste", "exemplo:9000", limites, nil)
	require.Error(t, err)
}

func TestCorpoGrandeDemaisERecusado(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`"`))
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	defer srv.Close()
	c, err := New("teste", srv.URL, limites, nil)
	require.NoError(t, err)
	c.max = 1024
	err = c.Get(context.Background(), "/", nil, new(string))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "limite de 1024 bytes")
}

func TestContextoCanceladoNaFila(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)

	c, err := New("teste", srv.URL, config.API{Concurrency: 1, Timeout: 5 * time.Second}, nil)
	require.NoError(t, err)
	go func() { _ = c.Get(context.Background(), "/", nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = c.Get(ctx, "/", nil, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestR12_DoSoLiberaAVagaAoFecharOCorpo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	c, err := New("teste", srv.URL, config.API{Concurrency: 1, Timeout: 5 * time.Second}, nil)
	require.NoError(t, err)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/a", nil)
	resp, err := c.Do(req)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/b", nil)
	resp2, err := c.Do(req2)
	if resp2 != nil {
		_ = resp2.Body.Close()
	}
	require.ErrorIs(t, err, context.DeadlineExceeded, "a vaga ainda está ocupada pelo corpo aberto")

	require.NoError(t, resp.Body.Close())
	require.NoError(t, resp.Body.Close(), "fechar de novo não libera duas vezes")
	req3, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/c", nil)
	resp3, err := c.Do(req3)
	require.NoError(t, err)
	_ = resp3.Body.Close()
	assert.Len(t, c.sem, 0)
}

func TestDoRecusaURLForaDaBase(t *testing.T) {
	c, err := New("teste", "http://exemplo.invalid", limites, nil)
	require.NoError(t, err)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://outro.invalid/x", nil)
	resp, err := c.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.Len(t, c.sem, 0, "vaga devolvida")
}

func TestR10_DoSoEnviaTokenParaABase(t *testing.T) {
	c, err := New("teste", "http://netbox:8080/nb", limites, bearer)
	require.NoError(t, err)
	for target, ok := range map[string]bool{
		"http://netbox:8080/nb/api/status/":       true,
		"http://netbox:8080/nb":                   true,
		"http://netbox:80801/nb/api/":             false,
		"http://netbox:8080/nbx/api/":             false,
		"https://netbox:8080/nb/api/":             false,
		"http://netbox.atacante.exemplo:8080/nb/": false,
	} {
		u, err := url.Parse(target)
		require.NoError(t, err)
		assert.Equal(t, ok, c.inBase(u), target)
	}
}
