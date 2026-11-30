package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

type servidor struct {
	base string
	stop context.CancelFunc
	done chan error
}

func subir(t *testing.T, cfg *config.Config) *servidor {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	s := &servidor{base: "http://" + ln.Addr().String(), stop: cancel, done: make(chan error, 1)}
	log := slog.New(slog.DiscardHandler)
	go func() { s.done <- serve(ctx, cfg, log, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-s.done:
			assert.NoError(t, err)
		case <-time.After(time.Minute):
			t.Error("serve não desligou")
		}
	})
	return s
}

func (s *servidor) readyz(t *testing.T, query ...string) (int, api.ReadyResponse) {
	t.Helper()
	target := s.base + "/readyz"
	if len(query) > 0 {
		target += "?" + query[0]
	}
	var body api.ReadyResponse
	var code int
	require.Eventually(t, func() bool {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		code = resp.StatusCode
		return json.NewDecoder(resp.Body).Decode(&body) == nil
	}, 30*time.Second, 100*time.Millisecond)
	return code, body
}

func fonteFalsa(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func cfgTeste(dbURL, netbox, netdisco, librenms string) *config.Config {
	cfg := config.Defaults()
	cfg.Env = config.EnvLocal
	cfg.DatabaseURL = dbURL
	cfg.NetBox.URL = netbox
	cfg.Netdisco.URL = netdisco
	cfg.LibreNMS.URL = librenms
	// Sem config.Load: os segredos fictícios que ele exigiria.
	cfg.Secrets.NetBoxToken = config.NewSecret("nbt_x.y")
	cfg.Secrets.NetdiscoToken = config.NewSecret("chave-ficticia")
	cfg.Secrets.LibreNMSToken = config.NewSecret("token-ficticio")
	return &cfg
}

func TestServeReadyzComTudoDePeEDepoisFonteFora(t *testing.T) {
	old := externalCheckTTL
	externalCheckTTL = 0 // sem cache: a queda da fonte aparece na hora
	t.Cleanup(func() { externalCheckTTL = old })
	dbURL := storetest.NewDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	pool, err := store.Connect(ctx, dbURL)
	require.NoError(t, err)
	_, err = store.Migrate(ctx, pool)
	require.NoError(t, err)
	pool.Close()

	nb, nd, ln := fonteFalsa(t), fonteFalsa(t), fonteFalsa(t)
	s := subir(t, cfgTeste(dbURL, nb.URL, nd.URL, ln.URL))

	code, body := s.readyz(t)
	assert.Equal(t, http.StatusOK, code, "%+v", body)

	nd.Close()
	code, body = s.readyz(t)
	assert.Equal(t, http.StatusOK, code, "ferramenta externa fora não deixa o serviço não pronto")
	assert.False(t, body.Checks["netdisco"].OK)
	assert.True(t, body.Checks["netdisco"].Optional)
	assert.True(t, body.Checks["database"].OK)

	code, _ = s.readyz(t, "strict=1")
	assert.Equal(t, http.StatusServiceUnavailable, code)
}

func TestServeReadyzFalhaComMigracaoPendente(t *testing.T) {
	dbURL := storetest.NewDB(t) // banco vazio, sem migrate
	nb, nd, ln := fonteFalsa(t), fonteFalsa(t), fonteFalsa(t)
	s := subir(t, cfgTeste(dbURL, nb.URL, nd.URL, ln.URL))

	code, body := s.readyz(t)
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Contains(t, body.Checks["database"].Error, "migrações pendentes")
}

func TestServeSobeComBancoForaEReadyzFalha(t *testing.T) {
	// Porta fechada: o banco não existe, mas o serve precisa subir e o
	// /readyz informar a falha.
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())

	nb, nd, ln := fonteFalsa(t), fonteFalsa(t), fonteFalsa(t)
	s := subir(t, cfgTeste("postgres://palantir@"+addr+"/palantir?sslmode=disable&connect_timeout=2", nb.URL, nd.URL, ln.URL))

	code, body := s.readyz(t)
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.False(t, body.Checks["database"].OK)

	hreq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.base+"/healthz", nil)
	resp, err := http.DefaultClient.Do(hreq)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestServeDesligaDeFormaGraciosa(t *testing.T) {
	nb, nd, ln := fonteFalsa(t), fonteFalsa(t), fonteFalsa(t)
	s := subir(t, cfgTeste("postgres://palantir@127.0.0.1:1/palantir?sslmode=disable", nb.URL, nd.URL, ln.URL))
	s.readyz(t)

	s.stop()
	select {
	case err := <-s.done:
		assert.NoError(t, err)
		s.done <- err // devolve para o Cleanup
	case <-time.After(time.Minute):
		t.Fatal("serve não desligou")
	}
}

func TestServePortalExigeUsuarioMasHealthNao(t *testing.T) {
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	nb, nd, ln := fonteFalsa(t), fonteFalsa(t), fonteFalsa(t)
	s := subir(t, cfgTeste("postgres://palantir@"+addr+"/palantir?sslmode=disable&connect_timeout=2", nb.URL, nd.URL, ln.URL))
	s.readyz(t)

	status := func(path, user string) int {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.base+path, nil)
		if user != "" {
			req.Header.Set("X-Forwarded-User", user)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, status("/healthz", ""))
	assert.Equal(t, http.StatusUnauthorized, status("/", ""))
	assert.Equal(t, http.StatusUnauthorized, status("/api/v1/status", ""))
	// 127.0.0.1 é proxy confiável por padrão: o cabeçalho vale.
	assert.Equal(t, http.StatusOK, status("/static/htmx-2.0.11.min.js", "noc"))
}
