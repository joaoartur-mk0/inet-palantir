package portal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDecider struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeDecider) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeDecider) Choices(context.Context) ([]Choice, []Choice, error) {
	return []Choice{{Slug: "pop-centro", Name: "POP-CENTRO"}}, []Choice{{Slug: "switch", Name: "Switch"}}, nil
}

func (f *fakeDecider) Approve(_ context.Context, _ int64, user string, a Approval) (string, error) {
	f.record("approve " + user + " " + a.Site + " " + a.Role)
	if a.Creds.SNMP != nil {
		f.record("snmp " + a.Creds.SNMP.Option + " " + a.Creds.SNMP.Secret)
	}
	if a.Site == "" {
		return "", &DecisionError{Status: http.StatusBadRequest, Msg: "escolha o site"}
	}
	// O nome do device vem do equipamento: a resposta precisa ser escapada.
	return "device <b>SW-NOVO</b> criado", nil
}

func (f *fakeDecider) Exception(_ context.Context, _ int64, user string) (string, error) {
	f.record("exception " + user)
	return "pendência marcada como exceção", nil
}

func (f *fakeDecider) Reopen(_ context.Context, _ int64, user string) (string, error) {
	f.record("reopen " + user)
	return "reaberta", nil
}

func (f *fakeDecider) Retry(_ context.Context, _ int64, user string) (string, error) {
	f.record("retry " + user)
	return "na fila", nil
}

func TestBotoesDeDecisaoPorTipo(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodGet, "/pendencias", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	// fakeStore: uma pendência import_sem_site aberta.
	assert.Contains(t, body, `hx-get="/pendencias/1/aprovar"`)
	assert.Contains(t, body, `hx-post="/pendencias/1/exception"`)
	assert.NotContains(t, body, "Tentar de novo", "só para provisionamento que falhou")

	viewer := e.do(t, http.MethodGet, "/pendencias", "fulano", nil, nil).Body.String()
	assert.NotContains(t, viewer, "/pendencias/1/aprovar")
}

func TestDecisoesSoParaApproverComCSRF(t *testing.T) {
	e := newManageEnv(t, true)
	for _, p := range []string{"/pendencias/1/approve", "/pendencias/1/exception", "/pendencias/1/reopen", "/pendencias/1/retry", "/api/v1/pending/1/exception"} {
		assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, p, "fulano", url.Values{"site": {"pop-centro"}}, e.csrf("fulano")).Code, "viewer: %s", p)
		assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, p, "chefe", url.Values{"site": {"pop-centro"}}, nil).Code, "sem csrf: %s", p)
	}
	assert.Empty(t, e.decider.calls)
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodGet, "/pendencias/1/aprovar", "fulano", nil, nil).Code)
}

func TestAprovarPeloPortal(t *testing.T) {
	e := newManageEnv(t, true)
	form := e.do(t, http.MethodGet, "/pendencias/1/aprovar", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, form.Code)
	assert.Contains(t, form.Body.String(), `<option value="pop-centro">`)
	assert.Contains(t, form.Body.String(), `hx-post="/pendencias/1/approve"`)
	assert.Contains(t, form.Body.String(), `name="snmp_comunidade"`, "o descoberto entra com a credencial SNMP (R7)")

	w := e.do(t, http.MethodPost, "/pendencias/1/approve", "chefe", url.Values{"site": {"pop-centro"}, "role": {"switch"},
		"snmp": {"1"}, "snmp_opcao": {"v2c"}, "snmp_comunidade": {"comunidade-de-teste"}}, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "device &lt;b&gt;SW-NOVO&lt;/b&gt; criado", w.Body.String(), "mensagem escapada para o htmx")
	assert.Equal(t, []string{"approve chefe pop-centro switch", "snmp v2c comunidade-de-teste"}, e.decider.calls)

	w = e.do(t, http.MethodPost, "/pendencias/1/approve", "chefe", url.Values{"role": {"switch"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "escolha o site")
}

func TestDecisoesPelaAPIJSON(t *testing.T) {
	e := newManageEnv(t, true)
	json := map[string]string{"Content-Type": "application/json"}
	for _, p := range []string{"exception", "reopen", "retry"} {
		w := e.do(t, http.MethodPost, "/api/v1/pending/1/"+p, "chefe", nil, json)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), `"message"`)
	}
	assert.Equal(t, http.StatusBadRequest, e.do(t, http.MethodPost, "/api/v1/pending/x/exception", "chefe", nil, json).Code)
	assert.Equal(t, []string{"exception chefe", "reopen chefe", "retry chefe"}, e.decider.calls)
}

func TestAprovarPelaAPIComCorpoJSON(t *testing.T) {
	e := newManageEnv(t, true)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/pending/1/approve", strings.NewReader(`{"site":"pop-centro","role":"switch","snmp_community":"comunidade-de-teste"}`))
	req.RemoteAddr = "10.0.0.1:5000"
	req.Header.Set("X-Forwarded-User", "chefe")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"approve chefe pop-centro switch", "snmp v2c comunidade-de-teste"}, e.decider.calls)
	assert.NotContains(t, w.Body.String(), "comunidade-de-teste", "o segredo não volta (R10)")

	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/pending/1/approve", strings.NewReader(`{site`))
	req.RemoteAddr = "10.0.0.1:5000"
	req.Header.Set("X-Forwarded-User", "chefe")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
