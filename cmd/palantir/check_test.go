package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

func TestCheckTodasAsFontesOK(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, out, errOut := runArgs(t, "check", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	assert.Regexp(t, `netbox\s+ok`, out)
	assert.Regexp(t, `netdisco\s+ok`, out)
	assert.Regexp(t, `librenms\s+ok`, out)
	// O NetBox falso não tem as rotas de wireless link e cable bundle: o
	// check avisa, sem falhar (M4.7).
	assert.Regexp(t, `netbox \(conexões\)\s+aviso: sem permissão de leitura em wireless-links, cable-bundles`, out)
}

func TestCheckClassificaFalhas(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	recusa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid or expired token"}`))
	}))
	t.Cleanup(recusa.Close)
	semRota := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(semRota.Close)
	morto := httptest.NewServer(http.NotFoundHandler())
	mortoURL := morto.URL
	morto.Close()

	raw, err := os.ReadFile(cfg)
	require.NoError(t, err)
	lines := strings.Split(string(raw), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "netdisco:"):
			lines[i] = `netdisco: { url: "` + recusa.URL + `" }`
		case strings.HasPrefix(l, "librenms:"):
			lines[i] = `librenms: { url: "` + mortoURL + `", timeout: 2s }`
		case strings.HasPrefix(l, "netbox:"):
			lines[i] = `netbox: { url: "` + semRota.URL + `", service_username: palantir }`
		}
	}
	require.NoError(t, os.WriteFile(cfg, []byte(strings.Join(lines, "\n")), 0o600))

	code, out, errOut := runArgs(t, "check", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "há ferramentas com problema")
	assert.Regexp(t, `netdisco\s+credencial recusada: .*HTTP 401: invalid or expired token`, out)
	assert.Regexp(t, `librenms\s+inacessível`, out)
	assert.Regexp(t, `netbox\s+rota não encontrada`, out)
	assert.NotContains(t, out, "nbt_x.y", "token nunca na saída (R10)")

	code, _, _ = runArgs(t, "check", "extra")
	assert.Equal(t, 2, code)
}

func TestCheckNetdiscoComLogin(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	raw, err := os.ReadFile(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfg, []byte(strings.Replace(string(raw), `netdisco: { url: "`, `netdisco: { auth: login, url: "`, 1)), 0o600))
	raw, err = os.ReadFile(sec)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(sec, []byte(strings.Replace(string(raw), `netdisco_token: "x"`, `netdisco_username: "leitura"`+"\n"+`netdisco_password: "senha-sentinela"`, 1)), 0o600))

	code, out, errOut := runArgs(t, "check", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut+out)
	assert.Regexp(t, `netdisco\s+ok`, out)
	assert.NotContains(t, out+errOut, "senha-sentinela")

	code, out, _ = runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--source", "netdisco")
	require.Equal(t, 0, code)
	assert.NotEmpty(t, out)
}

func TestCheckTimeoutInvalido(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, _, errOut := runArgs(t, "check", "--config", cfg, "--secrets", sec, "--timeout", "0s")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--timeout")
}

func TestNetdiscoCredenciaisPorPapel(t *testing.T) {
	cfg := &config.Config{Netdisco: config.Netdisco{Auth: config.NetdiscoAuthLogin}}
	cfg.Secrets.NetdiscoUsername = config.NewSecret("serve")
	cfg.Secrets.NetdiscoPassword = config.NewSecret("s1")
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))

	assert.Equal(t, "serve", netdiscoCredentials(cfg, log, roleServe).Username)
	assert.Equal(t, "serve", netdiscoCredentials(cfg, log, roleCLI).Username, "sem par próprio, usa o do serve")
	assert.Contains(t, buf.String(), "netdisco_cli_username")

	cfg.Secrets.NetdiscoCLIUsername = config.NewSecret("manual")
	cfg.Secrets.NetdiscoCLIPassword = config.NewSecret("s2")
	assert.Equal(t, "manual", netdiscoCredentials(cfg, log, roleCLI).Username)
	assert.Equal(t, "serve", netdiscoCredentials(cfg, log, roleServe).Username)

	cfg.Netdisco.Auth = config.NetdiscoAuthToken
	cfg.Secrets.NetdiscoToken = config.NewSecret("fixa")
	assert.Empty(t, netdiscoCredentials(cfg, log, roleCLI).Username, "token fixo vale para os dois")
}

func TestTrustedProxiesNormalizados(t *testing.T) {
	cfg := &config.Config{TrustedProxies: []string{" 127.0.0.1", "::ffff:10.0.0.1", "10.0.0.0/8"}}
	assert.Equal(t, []string{"127.0.0.1/32", "10.0.0.1/32", "10.0.0.0/8"}, trustedProxies(cfg))
}
