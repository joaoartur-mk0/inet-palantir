package portal

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
)

type fakeSecrets struct {
	mu   sync.Mutex
	set  map[string]string
	fail error
}

func (*fakeSecrets) Keys() []string { return []string{"netbox_token", "librenms_token"} }
func (f *fakeSecrets) Defined(context.Context) (map[string]bool, error) {
	return map[string]bool{"netbox_token": true}, nil
}

func (f *fakeSecrets) Set(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if f.set == nil {
		f.set = map[string]string{}
	}
	f.set[key] = value
	return nil
}

type manageEnv struct {
	r        *gin.Engine
	m        *Manage
	secrets  *fakeSecrets
	logs     *bytes.Buffer
	restarts chan struct{}
	queued   bool
	decider  *fakeDecider
}

func newManageEnv(t *testing.T, approver bool) *manageEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	e := &manageEnv{secrets: &fakeSecrets{}, logs: &bytes.Buffer{}, restarts: make(chan struct{}, 2), queued: true}
	log := slog.New(slog.NewJSONHandler(e.logs, nil))
	h, err := New(fakeStore{}, "teste", log)
	require.NoError(t, err)
	e.m = &Manage{
		Sources: []SourceCheck{
			{Name: "netbox", Ping: func(context.Context) error { return nil }},
			{Name: "librenms", Ping: func(context.Context) error { return errors.New("401 recusado") }},
		},
		Reconcile: func(context.Context) (bool, error) { return e.queued, nil },
		Secrets:   e.secrets,
		Restart:   func() { e.restarts <- struct{}{} },
		Log:       log,
	}
	require.NoError(t, h.EnableManage(e.m))
	e.decider = &fakeDecider{}
	h.Decider = e.decider
	e.r = gin.New()
	ac := api.AuthConfig{UserHeader: "X-Forwarded-User", Log: log, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")}}
	if approver {
		ac.Approvers = []string{"chefe"}
	}
	h.Register(e.r.Group("/", api.Authenticate(ac)))
	return e
}

func (e *manageEnv) do(t *testing.T, method, path, user string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, body)
	req.RemoteAddr = "10.0.0.1:5000"
	req.Header.Set("X-Forwarded-User", user)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func (e *manageEnv) csrf(user string) map[string]string {
	return map[string]string{"X-CSRF-Token": e.m.csrfToken(user)}
}

func TestGerenciaSoParaApprover(t *testing.T) {
	e := newManageEnv(t, true)
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodGet, "/gerencia", "fulano", nil, nil).Code)
	for _, p := range []string{"/gerencia/testar", "/gerencia/reconcile", "/gerencia/credencial", "/api/v1/run/reconcile"} {
		w := e.do(t, http.MethodPost, p, "fulano", url.Values{"chave": {"netbox_token"}, "valor": {"x"}}, e.csrf("fulano"))
		assert.Equal(t, http.StatusForbidden, w.Code, p)
	}
	assert.Empty(t, e.secrets.set)

	w := e.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Testar conexão")
	assert.Contains(t, w.Body.String(), "librenms_token")
	assert.Contains(t, w.Body.String(), e.m.csrfToken("chefe"))
}

func TestGerenciaExigeTokenCSRF(t *testing.T) {
	e := newManageEnv(t, true)
	form := url.Values{"chave": {"netbox_token"}, "valor": {"novo"}}
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/credencial", "chefe", form, nil).Code)
	// O token de outro usuário não vale.
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/credencial", "chefe", form, e.csrf("outro")).Code)
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/reconcile", "chefe", nil, nil).Code)
	assert.Empty(t, e.secrets.set)
	// A API JSON aceita Content-Type application/json no lugar do token.
	w := e.do(t, http.MethodPost, "/api/v1/run/reconcile", "chefe", nil, map[string]string{"Content-Type": "application/json"})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "enfileirado")
}

func TestGerenciaTestaAsFontes(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodPost, "/gerencia/testar", "chefe", nil, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "netbox")
	assert.Contains(t, w.Body.String(), "401 recusado")
	assert.NotContains(t, w.Body.String(), "<nav>", "trecho sem layout")
}

func TestGerenciaEnfileiraReconcile(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodPost, "/gerencia/reconcile", "chefe", nil, e.csrf("chefe"))
	assert.Contains(t, w.Body.String(), "enfileirado")
	e.queued = false
	w = e.do(t, http.MethodPost, "/gerencia/reconcile", "chefe", nil, e.csrf("chefe"))
	assert.Contains(t, w.Body.String(), "já há um reconcile")
}

func TestR10_CredencialTrocadaPeloPortalNaoApareceNoLogNemNaResposta(t *testing.T) {
	e := newManageEnv(t, true)
	e.m.RestartDelay = time.Millisecond
	const valor = "valor-super-secreto-123"
	w := e.do(t, http.MethodPost, "/gerencia/credencial", "chefe", url.Values{"chave": {"netbox_token"}, "valor": {valor}}, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, valor, e.secrets.set["netbox_token"])
	assert.NotContains(t, w.Body.String(), valor)
	assert.NotContains(t, e.logs.String(), valor)
	assert.Contains(t, e.logs.String(), `"usuario":"chefe"`, "auditoria: quem trocou")
	assert.Contains(t, e.logs.String(), `"chave":"netbox_token"`, "auditoria: qual chave")
	select {
	case <-e.restarts:
	case <-time.After(5 * time.Second):
		t.Fatal("o serviço não pediu reinício")
	}

	// A página nunca mostra o valor.
	page := e.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil)
	assert.NotContains(t, page.Body.String(), valor)
}

func TestGerenciaRecusaChaveDesconhecidaEFalhaDeValidacao(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodPost, "/gerencia/credencial", "chefe", url.Values{"chave": {"database_url"}, "valor": {"x"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = e.do(t, http.MethodPost, "/gerencia/credencial", "chefe", url.Values{"chave": {"netbox_token"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	e.secrets.fail = errors.New("validação falhou")
	w = e.do(t, http.MethodPost, "/gerencia/credencial", "chefe", url.Values{"chave": {"netbox_token"}, "valor": {"x"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "nada foi gravado")
	select {
	case <-e.restarts:
		t.Fatal("reinício sem credencial gravada")
	case <-time.After(50 * time.Millisecond):
	}
}
