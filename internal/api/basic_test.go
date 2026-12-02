package api

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

const senhaBasic = "senha-basic-sentinela"

func basicUsersTeste(t *testing.T) map[string][]byte {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(senhaBasic), bcrypt.MinCost)
	require.NoError(t, err)
	return map[string][]byte{"noc": h, "chefe": h}
}

func login(user, pw string) map[string]string {
	return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pw))}
}

func TestLoginBasicPedeUsuarioESenha(t *testing.T) {
	r := authRouter(t, AuthConfig{BasicUsers: basicUsersTeste(t), Approvers: []string{"chefe"}})
	w := pedir(r, http.MethodGet, "/ver", "10.0.0.9:5000", nil)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Header().Get("WWW-Authenticate"), `Basic realm="Palantir"`, "o navegador mostra o login")

	w = pedir(r, http.MethodGet, "/ver", "10.0.0.9:5000", login("noc", senhaBasic))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "noc viewer", w.Body.String())
	w = pedir(r, http.MethodGet, "/ver", "10.0.0.9:5000", login("chefe", senhaBasic))
	assert.Equal(t, "chefe approver", w.Body.String())

	for _, l := range []map[string]string{login("noc", "errada"), login("ninguem", senhaBasic), login("NOC", senhaBasic)} {
		w = pedir(r, http.MethodGet, "/ver", "10.0.0.8:5000", l)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	}
}

func TestLoginBasicIgnoraOCabecalhoDoProxy(t *testing.T) {
	r := authRouter(t, AuthConfig{BasicUsers: basicUsersTeste(t), Approvers: []string{"chefe"}, DevUser: "chefe"})
	// Mesmo vindo do "proxy" e com DevUser, sem login não entra.
	w := pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "chefe"})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	// Com login de noc, o cabeçalho não promove a chefe.
	hdr := login("noc", senhaBasic)
	hdr["X-Forwarded-User"] = "chefe"
	w = pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", hdr)
	assert.Equal(t, "noc viewer", w.Body.String())
}

func TestLoginBasicRespeitaAsOrigens(t *testing.T) {
	r := authRouter(t, AuthConfig{BasicUsers: basicUsersTeste(t), Sources: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}})
	assert.Equal(t, http.StatusForbidden, pedir(r, http.MethodGet, "/ver", "192.0.2.1:5000", login("noc", senhaBasic)).Code)
	assert.Equal(t, http.StatusOK, pedir(r, http.MethodGet, "/ver", "10.0.0.5:5000", login("noc", senhaBasic)).Code)
}

func TestLoginBasicBloqueiaDepoisDeCincoSenhasErradas(t *testing.T) {
	b := newBasicAuth(basicUsersTeste(t))
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	for range maxFailures - 1 {
		assert.False(t, b.check("10.0.0.7", "noc", "errada"))
		b.fail("10.0.0.7")
	}
	assert.False(t, b.blocked("10.0.0.7"), "quatro erros ainda não bloqueiam")
	b.fail("10.0.0.7")
	assert.True(t, b.blocked("10.0.0.7"))
	assert.False(t, b.blocked("10.0.0.8"), "o bloqueio é por IP")
	now = now.Add(failureWindow + time.Second)
	assert.False(t, b.blocked("10.0.0.7"), "o bloqueio passa")

	// Pelo roteador: o IP bloqueado recebe 429 mesmo com a senha certa.
	r := gin.New()
	ac := AuthConfig{BasicUsers: basicUsersTeste(t), Log: slog.New(slog.DiscardHandler)}
	r.GET("/ver", Authenticate(ac), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	for range maxFailures {
		pedir(r, http.MethodGet, "/ver", "10.0.0.6:5000", login("noc", "errada"))
	}
	assert.Equal(t, http.StatusTooManyRequests, pedir(r, http.MethodGet, "/ver", "10.0.0.6:5000", login("noc", senhaBasic)).Code)
	assert.Equal(t, http.StatusOK, pedir(r, http.MethodGet, "/ver", "10.0.0.5:5000", login("noc", senhaBasic)).Code)
}

func TestLoginBasicGuardaOLoginConferido(t *testing.T) {
	b := newBasicAuth(basicUsersTeste(t))
	require.True(t, b.check("10.0.0.1", "noc", senhaBasic))
	// Troca o hash: dentro do prazo, o login conferido vale sem novo bcrypt.
	b.users["noc"] = []byte("invalido")
	assert.True(t, b.check("10.0.0.1", "noc", senhaBasic))
	assert.False(t, b.check("10.0.0.1", "noc", "outra"), "senha diferente não usa o cache")
	b.now = func() time.Time { return time.Now().Add(loginCacheTTL + time.Second) }
	assert.False(t, b.check("10.0.0.1", "noc", senhaBasic), "vencido, confere de novo")
}

func TestR10_LoginBasicNaoRegistraASenha(t *testing.T) {
	var logs bytes.Buffer
	gin.SetMode(gin.TestMode)
	r := gin.New()
	users := basicUsersTeste(t)
	ac := AuthConfig{BasicUsers: users, Log: slog.New(slog.NewJSONHandler(&logs, nil))}
	r.GET("/ver", Authenticate(ac), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	pedir(r, http.MethodGet, "/ver", "10.0.0.6:5000", login("noc", "senha-errada-sentinela"))
	w := pedir(r, http.MethodGet, "/ver", "10.0.0.6:5000", login("noc", senhaBasic))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, logs.String(), "usuário ou senha incorretos")
	for _, s := range []string{"senha-errada-sentinela", senhaBasic, string(users["noc"])} {
		assert.NotContains(t, logs.String()+w.Body.String(), s)
	}
}

func TestLoginBasicTabelaCheiaContinuaContando(t *testing.T) {
	b := newBasicAuth(basicUsersTeste(t))
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	for i := range maxTrackedIPs {
		b.fails[fmt.Sprintf("ip-%d", i)] = &attempts{n: 1, first: now.Add(time.Duration(i) * time.Millisecond)}
	}
	for range maxFailures {
		b.fail("10.9.9.9")
	}
	assert.True(t, b.blocked("10.9.9.9"), "o IP novo é contado mesmo com a tabela cheia")
	assert.NotContains(t, b.fails, "ip-0", "sai o mais antigo")
	assert.LessOrEqual(t, len(b.fails), maxTrackedIPs)
}

func TestLoginBasicLoginEmCacheZeraAsTentativas(t *testing.T) {
	b := newBasicAuth(basicUsersTeste(t))
	require.True(t, b.check("10.0.0.1", "noc", senhaBasic))
	for range maxFailures - 1 {
		b.fail("10.0.0.1")
	}
	require.True(t, b.check("10.0.0.1", "noc", senhaBasic), "pelo cache")
	b.fail("10.0.0.1")
	assert.False(t, b.blocked("10.0.0.1"), "o login certo zerou a contagem")
}

func TestLoginBasicBloqueadoInformaQuandoTentarDeNovo(t *testing.T) {
	r := gin.New()
	ac := AuthConfig{BasicUsers: basicUsersTeste(t), Log: slog.New(slog.DiscardHandler)}
	r.GET("/ver", Authenticate(ac), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	for range maxFailures {
		pedir(r, http.MethodGet, "/ver", "10.0.0.6:5000", login("noc", "errada"))
	}
	w := pedir(r, http.MethodGet, "/ver", "10.0.0.6:5000", login("noc", senhaBasic))
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
}
