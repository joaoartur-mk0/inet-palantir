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

type fakeProfiles struct {
	mu   sync.Mutex
	got  []ProfileInput
	fail error
}

func (f *fakeProfiles) Profiles(context.Context) ([]Profile, error) {
	return []Profile{{Name: "padrao-rb", SNMP: &ProfileBlock{Option: "v2c"}, RouterOS: &ProfileBlock{User: "palantir", Option: "api-ssl"}}}, nil
}

func (f *fakeProfiles) SetProfile(_ context.Context, in ProfileInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.got = append(f.got, in)
	return nil
}

type manageEnv struct {
	r        *gin.Engine
	m        *Manage
	secrets  *fakeSecrets
	profiles *fakeProfiles
	logs     *bytes.Buffer
	restarts chan struct{}
	queued   bool
	synced   int
	decider  *fakeDecider
	devices  *fakeDevices
	enqueued []int
}

func newManageEnv(t *testing.T, approver bool) *manageEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	e := &manageEnv{secrets: &fakeSecrets{}, profiles: &fakeProfiles{}, logs: &bytes.Buffer{}, restarts: make(chan struct{}, 2), queued: true}
	log := slog.New(slog.NewJSONHandler(e.logs, nil))
	h, err := New(fakeStore{}, "teste", log)
	require.NoError(t, err)
	e.m = &Manage{
		Sources: []SourceCheck{
			{Name: "netbox", Ping: func(context.Context) error { return nil }},
			{Name: "librenms", Ping: func(context.Context) error { return errors.New("401 recusado") }},
		},
		Reconcile: func(context.Context) (bool, error) { return e.queued, nil },
		Sync: func(context.Context) (bool, error) {
			e.synced++
			return e.queued, nil
		},
		Secrets:  e.secrets,
		Profiles: e.profiles,
		Restart:  func() { e.restarts <- struct{}{} },
		Log:      log,
	}
	require.NoError(t, h.EnableManage(e.m))
	e.decider = &fakeDecider{}
	h.Decider = e.decider
	e.devices = &fakeDevices{}
	h.Devices = e.devices
	h.Enqueue = func(_ context.Context, id int) (bool, error) {
		e.enqueued = append(e.enqueued, id)
		return len(e.enqueued) == 1, nil
	}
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
	for _, p := range []string{"/gerencia/testar", "/gerencia/reconcile", "/gerencia/credencial", "/gerencia/perfil", "/api/v1/run/reconcile"} {
		w := e.do(t, http.MethodPost, p, "fulano", url.Values{"chave": {"netbox_token"}, "valor": {"x"}}, e.csrf("fulano"))
		assert.Equal(t, http.StatusForbidden, w.Code, p)
	}
	assert.Empty(t, e.secrets.set)
	assert.Empty(t, e.profiles.got)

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
	assert.NotContains(t, w.Body.String(), `class="topo"`, "trecho sem layout")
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

func TestR10_PerfilNaoVazaNoLogNemNaResposta(t *testing.T) {
	e := newManageEnv(t, true)
	e.m.RestartDelay = time.Millisecond
	const comunidade, senha = "comunidade-secreta-77", "senha-telnet-secreta-88"
	form := url.Values{
		"nome": {"olt-zte"}, "snmp": {"1"}, "snmp_opcao": {"v2c"}, "snmp_comunidade": {comunidade},
		"telnet": {"1"}, "telnet_usuario": {"leitura"}, "telnet_senha": {senha},
		// Bloco não marcado é ignorado, mesmo com campos preenchidos.
		"ssh_usuario": {"ignorado"}, "ssh_senha": {"ignorada"},
	}
	w := e.do(t, http.MethodPost, "/gerencia/perfil", "chefe", form, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, e.profiles.got, 1)
	in := e.profiles.got[0]
	assert.Equal(t, "olt-zte", in.Name)
	require.NotNil(t, in.SNMP)
	assert.Equal(t, BlockInput{Option: "v2c", Secret: comunidade}, *in.SNMP)
	require.NotNil(t, in.Telnet)
	assert.Equal(t, BlockInput{User: "leitura", Secret: senha}, *in.Telnet)
	assert.Nil(t, in.SSH)
	assert.Nil(t, in.RouterOS)
	for _, v := range []string{comunidade, senha} {
		assert.NotContains(t, w.Body.String(), v)
		assert.NotContains(t, e.logs.String(), v)
	}
	assert.Contains(t, e.logs.String(), `"perfil":"olt-zte"`, "auditoria: qual perfil")
	assert.Contains(t, e.logs.String(), `"usuario":"chefe"`, "auditoria: quem gravou")
	select {
	case <-e.restarts:
	case <-time.After(5 * time.Second):
		t.Fatal("o serviço não pediu reinício")
	}

	page := e.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, page.Code)
	assert.Contains(t, page.Body.String(), "padrao-rb")
	assert.Contains(t, page.Body.String(), "palantir (api-ssl)")
}

func TestPerfilRecusadoNaoReinicia(t *testing.T) {
	e := newManageEnv(t, true)
	e.profiles.fail = errors.New("snmp: informe a comunidade")
	w := e.do(t, http.MethodPost, "/gerencia/perfil", "chefe", url.Values{"nome": {"x"}, "snmp": {"1"}}, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "nada foi gravado: snmp: informe a comunidade")
	select {
	case <-e.restarts:
		t.Fatal("reinício sem perfil gravado")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestFormularioDoPerfilVemPreenchido(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodGet, "/gerencia/perfil?nome=padrao-rb", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `name="snmp" value="1" checked`)
	assert.Contains(t, body, `name="routeros" value="1" checked`)
	assert.NotContains(t, body, `name="ssh" value="1" checked`)
	assert.Contains(t, body, `name="routeros_usuario" placeholder="usuário" maxlength="256" value="palantir"`)
	assert.Contains(t, body, "em branco mantém")

	assert.Equal(t, http.StatusNotFound, e.do(t, http.MethodGet, "/gerencia/perfil?nome=outro", "chefe", nil, nil).Code)
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodGet, "/gerencia/perfil?nome=padrao-rb", "fulano", nil, nil).Code)
	page := e.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil).Body.String()
	assert.Contains(t, page, `hx-get="/gerencia/perfil?nome=padrao-rb"`)
}

func TestSincronizarSoParaApproverComCSRF(t *testing.T) {
	e := newManageEnv(t, true)
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/sincronizar", "fulano", nil, e.csrf("fulano")).Code, "viewer não sincroniza")
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, "/gerencia/sincronizar", "chefe", nil, nil).Code, "sem token CSRF")
	assert.Zero(t, e.synced)
	w := e.do(t, http.MethodPost, "/gerencia/sincronizar", "chefe", nil, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "sincronização enfileirada")
	assert.Contains(t, e.logs.String(), `"usuario":"chefe"`, "auditoria: quem pediu")
	e.queued = false
	w = e.do(t, http.MethodPost, "/api/v1/run/sync", "chefe", nil, map[string]string{"Content-Type": "application/json"})
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "já há uma sincronização")
	assert.Equal(t, 2, e.synced)
}

func TestBotaoSincronizarNoInicioENaGerencia(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodGet, "/", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `hx-post="/gerencia/sincronizar"`)
	w = e.do(t, http.MethodGet, "/gerencia", "chefe", nil, nil)
	assert.Contains(t, w.Body.String(), "Sincronizar agora")
	w = e.do(t, http.MethodGet, "/", "fulano", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "/gerencia/sincronizar", "viewer não vê o botão")
}

func TestResumoDaExecucaoComSincronizacao(t *testing.T) {
	base := `"mudancas":1,"gravadas":1,"nao_gravadas":0,"nao_resolvidos":2`
	assert.Equal(t, "1 mudanças, 1 gravadas, 0 não gravadas, 2 não resolvidos", summaryText([]byte("{"+base+"}")))
	got := summaryText([]byte("{" + base + `,"sincronizacao":{"criados":1,"so_librenms":3,"so_netdisco":0,"em_nenhuma":0,"enfileirados":4,"erro":"banco fora"}}`))
	assert.Equal(t, "1 mudanças, 1 gravadas, 0 não gravadas, 2 não resolvidos; sincronização: 1 criados, 3 só no LibreNMS, 0 só no Netdisco, 0 em nenhuma, 4 enfileirados (falha: banco fora)", got)
}
