package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func authRouter(t *testing.T, ac AuthConfig) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies([]string{"127.0.0.1"}))
	ac.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	if ac.UserHeader == "" {
		ac.UserHeader = "X-Forwarded-User"
	}
	ac.Log = slog.New(slog.DiscardHandler)
	g := r.Group("/", Authenticate(ac))
	g.GET("/ver", func(c *gin.Context) {
		u, role := CurrentUser(c)
		c.String(http.StatusOK, u+" "+role.String())
	})
	g.POST("/aprovar", RequireApprover(), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	return r
}

func pedir(r *gin.Engine, method, path, remote string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	req.RemoteAddr = remote
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPortalUsuarioDoProxyEPapeis(t *testing.T) {
	r := authRouter(t, AuthConfig{Approvers: []string{"Joao"}})
	w := pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "noc"})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "noc viewer", w.Body.String())
	w = pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "Joao"})
	assert.Equal(t, "Joao approver", w.Body.String())
	// O usuário do Caddy diferencia caixa: outro usuário não vira approver.
	w = pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "joao"})
	assert.Equal(t, "joao viewer", w.Body.String(), "approver_users diferencia caixa")

	w = pedir(r, http.MethodPost, "/aprovar", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "noc"})
	assert.Equal(t, http.StatusForbidden, w.Code, "viewer não aprova")
	w = pedir(r, http.MethodPost, "/aprovar", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "Joao"})
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPortalCabecalhoForaDoProxyNaoVale(t *testing.T) {
	r := authRouter(t, AuthConfig{Approvers: []string{"joao"}})
	// Conexão direta, sem o proxy: o cabeçalho é ignorado.
	w := pedir(r, http.MethodGet, "/ver", "10.9.9.9:5000", map[string]string{"X-Forwarded-User": "joao"})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	w = pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", nil)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "proxy sem usuário")
	w = pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "a\nb"})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPortalSoDaRedeDoNOC(t *testing.T) {
	r := authRouter(t, AuthConfig{Sources: []netip.Prefix{netip.MustParsePrefix("10.20.0.0/24")}})
	w := pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "noc", "X-Forwarded-For": "10.20.0.7"})
	assert.Equal(t, http.StatusOK, w.Code)
	w = pedir(r, http.MethodGet, "/ver", "127.0.0.1:5000", map[string]string{"X-Forwarded-User": "noc", "X-Forwarded-For": "192.0.2.50"})
	assert.Equal(t, http.StatusForbidden, w.Code, "fora da rede do NOC")
}

func TestPortalUsuarioDeTesteSemProxy(t *testing.T) {
	r := authRouter(t, AuthConfig{DevUser: "dev", Approvers: []string{"dev"}})
	w := pedir(r, http.MethodGet, "/ver", "10.9.9.9:5000", nil)
	assert.Equal(t, "dev approver", w.Body.String())
}
