package netdisco

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

// Credentials é a autenticação no Netdisco: a chave de API fixa (Token) ou
// usuário e senha (Username e Password), com que o Palantir obtém a chave
// em POST /login e obtém outra quando ela expira (docs/apis/netdisco).
type Credentials struct {
	Token    config.Secret
	Username string
	Password config.Secret
}

// authenticator fornece a chave enviada em cada requisição.
type authenticator interface {
	// key devolve a chave atual, fazendo login se ainda não houver uma.
	key(ctx context.Context) (string, error)
	// renew troca a chave stale, recusada com 401, por uma nova e a
	// devolve. ok é false quando não há como renovar (chave fixa).
	renew(ctx context.Context, stale string) (fresh string, ok bool, err error)
}

// staticKey é a chave fixa do secrets.yaml (netdisco_token).
type staticKey struct{ token config.Secret }

func (s staticKey) key(context.Context) (string, error) { return s.token.Reveal(), nil }
func (s staticKey) renew(context.Context, string) (string, bool, error) {
	return "", false, nil
}

// rejectCooldown é por quanto tempo o login não é tentado de novo depois de
// usuário ou senha recusados no /login: repetir o login a cada requisição
// poderia bloquear a conta (R12), e uma recusa passageira não pode
// desligar o Netdisco até reiniciar.
const rejectCooldown = 5 * time.Minute

// retryCooldown é o intervalo depois de um login que falhou por outro
// motivo (5xx, rede, timeout, resposta fora do contrato): curto, mas sem
// um login novo a cada leitura enquanto o Netdisco está com problema (R12).
const retryCooldown = 30 * time.Second

// renewInterval é o intervalo mínimo entre dois logins por chave recusada.
// Uma chave que expirou foi obtida bem antes; um 401 logo depois do login
// é outra coisa (rota que o usuário não pode chamar, outro processo com o
// mesmo usuário), e renovar de novo só viraria uma rajada de logins (R12).
// A requisição falha, e a chave atual continua valendo para as outras.
const renewInterval = 30 * time.Second

// errRenewTooSoon: a chave recusada foi obtida há menos de renewInterval.
var errRenewTooSoon = fmt.Errorf("chave obtida há menos de %s, sem novo login (rota sem permissão para o usuário ou outro processo com o mesmo usuário)", renewInterval)

// loginKey obtém a chave por login e a guarda só em memória: nunca vai para
// log, banco ou arquivo (R10). Um único login por vez, compartilhado por
// quem precisar de chave nesse meio-tempo; cada um espera só até o próprio
// prazo. O login roda com prazo próprio (netdisco.timeout), para o prazo
// curto de um chamador (o /readyz) não derrubar o login dos outros.
type loginKey struct {
	login   *httpapi.Client // POST /login com HTTP Basic, uma requisição por vez
	timeout time.Duration
	now     func() time.Time

	mu       sync.Mutex
	current  string
	inflight chan struct{} // fechado quando o login em andamento termina
	failed   error         // última falha de login, devolvida até blockTo
	blockTo  time.Time
	loginAt  time.Time // quando a chave atual foi obtida
}

func newLoginKey(baseURL string, api config.API, user string, password config.Secret) (*loginKey, error) {
	basic := func(r *http.Request) { r.SetBasicAuth(user, password.Reveal()) }
	c, err := httpapi.New("netdisco", baseURL, config.API{Concurrency: 1, Timeout: api.Timeout}, basic)
	if err != nil {
		return nil, err
	}
	return &loginKey{login: c, timeout: api.Timeout, now: time.Now}, nil
}

func (l *loginKey) key(ctx context.Context) (string, error) { return l.obtain(ctx, "") }

func (l *loginKey) renew(ctx context.Context, stale string) (string, bool, error) {
	k, err := l.obtain(ctx, stale)
	return k, true, err
}

// obtain devolve uma chave diferente de stale ("" = qualquer uma): a atual,
// ou a do login em andamento, ou a de um login novo.
func (l *loginKey) obtain(ctx context.Context, stale string) (string, error) {
	l.mu.Lock()
	if l.current != "" && l.current != stale {
		k := l.current
		l.mu.Unlock()
		return k, nil
	}
	if stale != "" && l.current == stale && l.now().Sub(l.loginAt) < renewInterval {
		l.mu.Unlock()
		return "", errRenewTooSoon
	}
	if l.failed != nil && l.now().Before(l.blockTo) {
		err := l.failed
		l.mu.Unlock()
		return "", err
	}
	ch := l.inflight
	if ch == nil {
		ch = make(chan struct{})
		// A chave atual fica até o login novo sair: se ele falhar, as rotas
		// que a aceitam continuam funcionando.
		l.inflight, l.failed = ch, nil
		go l.run(context.WithoutCancel(ctx), ch)
	}
	l.mu.Unlock()

	select {
	case <-ch:
	case <-ctx.Done():
		return "", fmt.Errorf("netdisco: login: %w", ctx.Err())
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.current != "" && l.current != stale:
		return l.current, nil
	case l.failed != nil:
		return "", l.failed
	default:
		return "", errors.New("netdisco: login: o Netdisco devolveu a mesma chave recusada")
	}
}

// block guarda err como resposta de todo pedido de chave por d. Precisa de l.mu.
func (l *loginKey) block(err error, d time.Duration) {
	l.failed, l.blockTo = err, l.now().Add(d)
}

// run faz o login e publica o resultado para quem espera em ch.
// base é o contexto de quem iniciou, sem o cancelamento dele.
func (l *loginKey) run(base context.Context, ch chan struct{}) {
	ctx, cancel := context.WithTimeout(base, l.timeout)
	defer cancel()
	k, err := l.doLogin(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		l.current, l.loginAt = k, l.now()
	}
	var se *httpapi.StatusError
	switch {
	case err == nil:
	case errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden):
		l.block(err, rejectCooldown)
	default:
		l.block(err, retryCooldown)
	}
	l.inflight = nil
	close(ch)
}

// doLogin chama POST /login e devolve a chave.
func (l *loginKey) doLogin(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.login.BaseURL()+"/login", http.NoBody) //nolint:gosec // netdisco.url da configuração; httpapi.Do confere a URL base
	if err != nil {
		return "", fmt.Errorf("netdisco: login: %w", err)
	}
	resp, err := l.login.Do(req)
	if err != nil {
		return "", fmt.Errorf("netdisco: login: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return "", fmt.Errorf("netdisco: login: ler resposta: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		se := &httpapi.StatusError{Tool: "netdisco", Method: http.MethodPost, Path: "/login", Status: resp.StatusCode}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			se.Message = "usuário ou senha recusados"
		}
		return "", se
	}
	var out struct {
		APIKey string `json:"api_key"`
	}
	if json.Unmarshal(body, &out) != nil || out.APIKey == "" {
		return "", errors.New("netdisco: login: resposta sem api_key (confira netdisco.url: um proxy redirecionando o POST /login devolve a página em vez da chave)")
	}
	return out.APIKey, nil
}

// keyCtx leva a chave da requisição até o cabeçalho: a chave enviada é a
// mesma que renew recebe se o Netdisco a recusar.
type keyCtx struct{}
