package portal

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
)

// SourceCheck é uma ferramenta testada pelo botão "testar conexão": a
// mesma leitura autenticada leve do palantir check e do /readyz.
type SourceCheck struct {
	Name string
	Ping func(context.Context) error
}

type actorKey struct{}

// WithActor guarda no ctx quem pediu a troca, para o histórico do
// armazenamento dos segredos (ADR 0009).
func WithActor(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, actorKey{}, user)
}

// ActorFrom devolve quem pediu a troca; vazio fora de uma requisição do
// portal.
func ActorFrom(ctx context.Context) string {
	s, _ := ctx.Value(actorKey{}).(string)
	return s
}

// SecretStore troca credenciais do secrets.yaml. Set valida o arquivo
// inteiro antes de gravar e nunca devolve o valor numa mensagem (R10).
type SecretStore interface {
	// Keys são as chaves que podem ser trocadas.
	Keys() []string
	// Defined diz quais chaves têm valor (nunca o valor).
	Defined(ctx context.Context) (map[string]bool, error)
	Set(ctx context.Context, key, value string) error
}

// StoredCreds são as credenciais guardadas de um device como o portal as
// mostra: os tipos que ele tem, com usuário, versão ou transporte, sem
// nenhum segredo (R10).
type StoredCreds struct {
	SNMP, SSH, Telnet, RouterOS *StoredBlock
}

// StoredBlock é um tipo de credencial guardado, sem o segredo. Option é a
// versão do SNMP ou o transporte do RouterOS.
type StoredBlock struct {
	User, Option string
}

// BlockInput é um bloco do formulário. Secret (senha ou comunidade) em
// branco mantém o valor atual.
type BlockInput struct {
	User, Option, Secret string
}

// Manage é a área de gerência do portal, só para approver: estado das
// fontes, reconcile sob demanda e troca de credenciais.
type Manage struct {
	Sources []SourceCheck
	// Verdict resume o resultado de um teste para o operador.
	Verdict func(error) string
	// Reconcile põe um reconcile na fila; false se já havia um na fila ou
	// rodando. nil desliga o botão.
	Reconcile func(context.Context) (bool, error)
	// Sync põe na fila o ciclo do Sincronizar (M4.9): importa o que as
	// fontes veem e leva ao LibreNMS e ao Netdisco o que falta numa delas.
	// false se já havia um na fila ou rodando. nil desliga o botão.
	Sync func(context.Context) (bool, error)
	// Secrets nil desliga a troca de credenciais.
	Secrets SecretStore
	// Settings nil (config_storage: file) desliga a edição das
	// configurações pelo portal.
	Settings SettingsStore
	// Restart reinicia o serviço para ele ler a credencial nova.
	Restart func()
	// RestartDelay dá tempo de a resposta chegar ao navegador.
	RestartDelay time.Duration
	Log          *slog.Logger

	// csrfKey assina os tokens CSRF; aleatória a cada início do serve.
	csrfKey     []byte
	restartOnce sync.Once
}

// checkTimeout é o prazo do teste de todas as fontes juntas.
const checkTimeout = 30 * time.Second

// secretTimeout é o prazo para validar e gravar uma credencial.
const secretTimeout = 30 * time.Second

// maxSecretLen limita o valor recebido pelo formulário.
const maxSecretLen = 4096

// init prepara a chave CSRF.
func (m *Manage) init() error {
	m.csrfKey = make([]byte, 32)
	if _, err := rand.Read(m.csrfKey); err != nil {
		return fmt.Errorf("chave csrf: %w", err)
	}
	if m.Verdict == nil {
		m.Verdict = func(err error) string {
			if err == nil {
				return "ok"
			}
			return "erro: " + err.Error()
		}
	}
	if m.Log == nil {
		m.Log = slog.New(slog.DiscardHandler)
	}
	return nil
}

// csrfToken é o token CSRF do usuário: HMAC do usuário com a chave do
// processo. Vai no cabeçalho X-CSRF-Token de toda requisição do htmx.
func (m *Manage) csrfToken(user string) string {
	mac := hmac.New(sha256.New, m.csrfKey)
	mac.Write([]byte(user))
	return hex.EncodeToString(mac.Sum(nil))
}

// requireCSRF recusa um POST sem o token do usuário. A API JSON aceita
// também Content-Type application/json, que um formulário de outro site
// não consegue enviar sem a permissão do CORS.
func (m *Manage) requireCSRF(allowJSON bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, _ := api.CurrentUser(c)
		tok := c.GetHeader("X-CSRF-Token")
		ok := tok != "" && hmac.Equal([]byte(tok), []byte(m.csrfToken(user)))
		if !ok && allowJSON {
			mt, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
			ok = mt == "application/json"
		}
		if !ok {
			m.Log.WarnContext(c.Request.Context(), "portal: token csrf ausente ou inválido", "usuario", user, "rota", c.FullPath())
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	}
}

func (m *Manage) register(g *gin.RouterGroup, h *Handler) {
	a := g.Group("/", api.RequireApprover())
	a.GET("/gerencia", func(c *gin.Context) { m.page(c, h) })
	a.POST("/gerencia/testar", m.requireCSRF(false), func(c *gin.Context) { m.test(c, h) })
	a.POST("/gerencia/reconcile", m.requireCSRF(false), m.reconcileForm)
	a.POST("/gerencia/credencial", m.requireCSRF(false), m.setSecret)
	a.POST("/api/v1/run/reconcile", m.requireCSRF(true), m.reconcileAPI)
	a.POST("/gerencia/sincronizar", m.requireCSRF(false), m.syncForm)
	a.POST("/api/v1/run/sync", m.requireCSRF(true), m.syncAPI)
	a.POST("/gerencia/configuracoes", m.requireCSRF(false), m.settingForm)
	a.GET("/api/v1/settings", m.settingsAPI)
	a.PUT("/api/v1/settings/:key", m.requireCSRF(true), m.putSettingAPI)
	if h.Decider != nil {
		m.registerDecisions(a, h)
	}
}

type managePage struct {
	Sources   []string
	Reconcile bool
	Sync      bool
	Keys      []string
	Defined   map[string]bool
	SecretErr string
	Config    settingsSection
}

func (m *Manage) page(c *gin.Context, h *Handler) {
	p := managePage{Reconcile: m.Reconcile != nil, Sync: m.Sync != nil}
	for _, s := range m.Sources {
		p.Sources = append(p.Sources, s.Name)
	}
	if m.Secrets != nil {
		p.Keys = m.Secrets.Keys()
		ctx, cancel := context.WithTimeout(c.Request.Context(), queryLimit)
		d, err := m.Secrets.Defined(ctx)
		cancel()
		if err != nil {
			m.Log.ErrorContext(c.Request.Context(), "portal: ler estado das credenciais", "erro", err.Error())
			p.SecretErr = "não foi possível ler o secrets.yaml; veja o log do serviço"
		}
		p.Defined = d
	}
	p.Config = m.settingsPage(c.Request.Context())
	h.render(c, "gerencia", p)
}

type checkResult struct {
	Name, Verdict string
	OK            bool
}

func (m *Manage) test(c *gin.Context, h *Handler) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), checkTimeout)
	defer cancel()
	res := make([]checkResult, len(m.Sources))
	var wg sync.WaitGroup
	for i, s := range m.Sources {
		wg.Go(func() {
			err := s.Ping(ctx)
			res[i] = checkResult{Name: s.Name, Verdict: m.Verdict(err), OK: err == nil}
		})
	}
	wg.Wait()
	h.fragment(c, "fontes", res)
}

func (m *Manage) enqueue(c *gin.Context) (string, int) {
	if m.Reconcile == nil {
		return "reconcile desligado neste serviço", http.StatusServiceUnavailable
	}
	user, _ := api.CurrentUser(c)
	queued, err := m.Reconcile(c.Request.Context())
	if err != nil {
		m.Log.ErrorContext(c.Request.Context(), "portal: enfileirar reconcile", "usuario", user, "erro", err.Error())
		return "não foi possível enfileirar o reconcile; veja o log do serviço", http.StatusInternalServerError
	}
	if !queued {
		return "já há um reconcile na fila ou rodando; o resultado aparece em Execuções", http.StatusOK
	}
	m.Log.InfoContext(c.Request.Context(), "reconcile pedido pelo portal", "usuario", user)
	return "reconcile enfileirado; o resultado aparece em Execuções", http.StatusOK
}

// sync põe na fila o ciclo do Sincronizar (M4.9).
func (m *Manage) sync(c *gin.Context) (string, int) {
	if m.Sync == nil {
		return "sincronização desligada neste serviço", http.StatusServiceUnavailable
	}
	user, _ := api.CurrentUser(c)
	queued, err := m.Sync(c.Request.Context())
	if err != nil {
		m.Log.ErrorContext(c.Request.Context(), "portal: enfileirar sincronização", "usuario", user, "erro", err.Error())
		return "não foi possível enfileirar a sincronização; veja o log do serviço", http.StatusInternalServerError
	}
	if !queued {
		return "já há uma sincronização na fila ou rodando; o resultado aparece em Execuções", http.StatusOK
	}
	m.Log.InfoContext(c.Request.Context(), "sincronização pedida pelo portal", "usuario", user)
	return "sincronização enfileirada; o resultado aparece em Execuções", http.StatusOK
}

func (m *Manage) syncForm(c *gin.Context) {
	msg, code := m.sync(c)
	message(c, code, msg)
}

func (m *Manage) syncAPI(c *gin.Context) {
	msg, code := m.sync(c)
	c.JSON(code, gin.H{"message": msg})
}

func (m *Manage) reconcileForm(c *gin.Context) {
	msg, code := m.enqueue(c)
	message(c, code, msg)
}

func (m *Manage) reconcileAPI(c *gin.Context) {
	msg, code := m.enqueue(c)
	c.JSON(code, gin.H{"message": msg})
}

// setSecret troca uma credencial. O valor só passa pelo formulário e pelo
// SecretStore: nunca vai para log, resposta ou banco (R10). O log de
// auditoria registra quem trocou qual chave.
func (m *Manage) setSecret(c *gin.Context) {
	ctx := c.Request.Context()
	user, _ := api.CurrentUser(c)
	if m.Secrets == nil {
		message(c, http.StatusServiceUnavailable, "troca de credenciais desligada neste serviço")
		return
	}
	key := c.PostForm("chave")
	value := c.PostForm("valor")
	switch {
	case !slices.Contains(m.Secrets.Keys(), key):
		message(c, http.StatusBadRequest, "chave desconhecida")
		return
	case value == "":
		message(c, http.StatusBadRequest, "informe o valor")
		return
	case len(value) > maxSecretLen:
		message(c, http.StatusBadRequest, "valor longo demais")
		return
	}
	sctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	if err := m.Secrets.Set(WithActor(sctx, user), key, value); err != nil {
		m.Log.WarnContext(ctx, "portal: troca de credencial recusada", "usuario", user, "chave", key, "erro", err.Error())
		message(c, http.StatusBadRequest, "nada foi gravado: "+err.Error())
		return
	}
	m.Log.InfoContext(ctx, "credencial trocada pelo portal", "usuario", user, "chave", key)
	if m.Restart == nil {
		message(c, http.StatusOK, fmt.Sprintf("%s gravada; reinicie o serviço para usá-la", key))
		return
	}
	message(c, http.StatusOK, fmt.Sprintf("%s gravada; o Palantir reinicia em instantes para usá-la", key))
	m.restart(ctx, user)
}

// credentialBlocks lê os blocos de credencial de um formulário (device ou
// aprovação): cada bloco marcado vira um BlockInput; os demais ficam nil.
func credentialBlocks(c *gin.Context) Credentials {
	var in Credentials
	block := func(prefix, secretField string) *BlockInput {
		if c.PostForm(prefix) == "" {
			return nil
		}
		return &BlockInput{
			User:   c.PostForm(prefix + "_usuario"),
			Option: c.PostForm(prefix + "_opcao"),
			Secret: c.PostForm(prefix + "_" + secretField),
		}
	}
	in.SNMP = block("snmp", "comunidade")
	in.SSH = block("ssh", "senha")
	in.Telnet = block("telnet", "senha")
	in.RouterOS = block("routeros", "senha")
	return in
}

// restart agenda um único reinício do serviço.
func (m *Manage) restart(ctx context.Context, user string) {
	m.restartOnce.Do(func() {
		m.Log.InfoContext(ctx, "reinício pedido pelo portal", "usuario", user)
		time.AfterFunc(m.RestartDelay, m.Restart)
	})
}

// errNoManage: a página de gerência sem Manage configurado.
var errNoManage = errors.New("gerência desligada")

// fragment renderiza um trecho para o htmx, sem o layout.
func (h *Handler) fragment(c *gin.Context, name string, data any) {
	t, ok := h.pages["gerencia"]
	if !ok {
		h.fail(c, name, errNoManage)
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	if err := t.ExecuteTemplate(c.Writer, name, data); err != nil {
		h.Log.ErrorContext(c.Request.Context(), "trecho do portal", "trecho", name, "erro", err.Error())
	}
}

// EnableManage liga a área de gerência. Chame antes de Register.
func (h *Handler) EnableManage(m *Manage) error {
	if err := m.init(); err != nil {
		return err
	}
	t, err := template.New("").Funcs(h.funcs()).ParseFS(templateFS, "templates/layout.html", "templates/gerencia.html")
	if err != nil {
		return fmt.Errorf("template gerencia: %w", err)
	}
	h.pages["gerencia"] = t
	h.Manage = m
	return nil
}

// message responde um texto curto para o htmx, que o insere como HTML:
// escapado, porque pode trazer nomes vindos dos equipamentos ou de erros.
func message(c *gin.Context, code int, msg string) {
	c.Header("Cache-Control", "no-store")
	c.Data(code, "text/html; charset=utf-8", []byte(template.HTMLEscapeString(msg)))
}
