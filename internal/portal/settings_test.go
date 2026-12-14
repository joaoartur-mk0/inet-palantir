package portal

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSettings struct {
	mu    sync.Mutex
	saved map[string]string
	by    string
}

func (f *fakeSettings) Settings(context.Context) ([]Setting, error) {
	return []Setting{
		{Key: "modes", Value: "import: apply\n", UpdatedBy: "semeadura", UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
		{Key: "schedules", Value: "reconcile: 1h0m0s\n", UpdatedBy: "chefe", UpdatedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), Restart: RestartNote("schedules")},
	}, nil
}

func (f *fakeSettings) Save(_ context.Context, key, value, user string) error {
	if strings.Contains(value, "invalido") {
		return fmt.Errorf("%w: modes.import: valor %q desconhecido", ErrSettingInvalid, "invalido")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saved == nil {
		f.saved = map[string]string{}
	}
	f.saved[key] = value
	f.by = user
	return nil
}

func (f *fakeSettings) SettingHistory(context.Context, int) ([]SettingChange, error) {
	return []SettingChange{{Key: "modes", Value: "import: apply\n", ChangedBy: "chefe", ChangedAt: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}}, nil
}

func (f *fakeSettings) SecretHistory(context.Context, int) ([]SecretChange, error) {
	return []SecretChange{{Name: "netbox_token", Action: "set", ChangedBy: "chefe", ChangedAt: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}}, nil
}

func settingsEnv(t *testing.T) (*manageEnv, *fakeSettings) {
	t.Helper()
	e := newManageEnv(t, true)
	f := &fakeSettings{}
	e.m.Settings = f
	return e, f
}

func putJSON(t *testing.T, e *manageEnv, path, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, path, strings.NewReader(body))
	req.RemoteAddr = "10.0.0.1:5000"
	req.Header.Set("X-Forwarded-User", user)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func TestConfiguracoesNaGerencia(t *testing.T) {
	e, _ := settingsEnv(t)
	w := e.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Configurações")
	assert.Contains(t, body, "import: apply")
	assert.Contains(t, body, "vale ao reiniciar")
	assert.Contains(t, body, "Histórico dos segredos")
	assert.Contains(t, body, "netbox_token")

	// Sem banco (config_storage: file), a seção manda editar o arquivo.
	e2 := newManageEnv(t, true)
	w = e2.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil)
	assert.Contains(t, w.Body.String(), "config_storage: file")
}

func TestConfiguracaoSoParaApproverComCSRF(t *testing.T) {
	e, f := settingsEnv(t)
	form := url.Values{"chave": {"modes"}, "valor": {"import: dry-run\n"}}
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/configuracoes", "fulano", form, e.csrf("fulano")).Code, "viewer não grava")
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodGet, "/api/v1/settings", "fulano", nil, nil).Code, "viewer não lê")
	assert.Equal(t, http.StatusForbidden, putJSON(t, e, "/api/v1/settings/modes", "fulano", `{"value":"import: apply"}`).Code)
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/configuracoes", "chefe", form, nil).Code, "sem token CSRF")
	assert.Empty(t, f.saved)

	w := e.do(t, http.MethodPost, "/gerencia/configuracoes", "chefe", form, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "vale no ciclo seguinte")
	assert.Equal(t, "import: dry-run\n", f.saved["modes"])
	assert.Equal(t, "chefe", f.by)
	assert.Contains(t, e.logs.String(), `"chave":"modes"`, "auditoria: quem trocou o quê")
	assert.Empty(t, e.restarts, "modes não reinicia")
}

func TestConfiguracaoInvalidaNaoGrava(t *testing.T) {
	e, f := settingsEnv(t)
	w := e.do(t, http.MethodPost, "/gerencia/configuracoes", "chefe", url.Values{"chave": {"modes"}, "valor": {"import: invalido"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "nada foi gravado")
	w = e.do(t, http.MethodPost, "/gerencia/configuracoes", "chefe", url.Values{"chave": {"netbox"}, "valor": {"url: x"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code, "grupo fora do banco")
	assert.Contains(t, w.Body.String(), "desconhecida")
	assert.Empty(t, f.saved)
}

func TestConfiguracaoDeSubidaReinicia(t *testing.T) {
	e, f := settingsEnv(t)
	e.m.RestartDelay = 0
	w := e.do(t, http.MethodPost, "/gerencia/configuracoes", "chefe", url.Values{"chave": {"schedules"}, "valor": {"reconcile: 30m"}}, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "reinicia em instantes")
	assert.Equal(t, "reconcile: 30m", f.saved["schedules"])
	select {
	case <-e.restarts:
	case <-time.After(2 * time.Second):
		t.Fatal("schedules gravado sem reiniciar")
	}
	w = e.do(t, http.MethodPost, "/gerencia/configuracoes", "chefe", url.Values{"chave": {"provision"}, "valor": {"removal_grace: 24h"}}, e.csrf("chefe"))
	assert.Contains(t, w.Body.String(), "concurrency e job_timeout valem ao reiniciar")
}

func TestAPISettings(t *testing.T) {
	e, f := settingsEnv(t)
	w := e.do(t, http.MethodGet, "/api/v1/settings", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"key":"modes"`)
	assert.Contains(t, w.Body.String(), `"restart":"vale ao reiniciar"`)

	w = putJSON(t, e, "/api/v1/settings/modes", "chefe", `{"value":"import: apply\nprovision: apply\n"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "import: apply\nprovision: apply\n", f.saved["modes"])

	w = putJSON(t, e, "/api/v1/settings/modes", "chefe", `{"valor":"x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = putJSON(t, e, "/api/v1/settings/modes", "chefe", `{"value":"import: invalido"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "nada foi gravado")

	e.m.Settings = nil
	w = e.do(t, http.MethodGet, "/api/v1/settings", "chefe", nil, nil)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
