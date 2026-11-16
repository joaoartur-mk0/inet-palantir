package netdisco

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

const senha = "senha-ficticia-sentinela"

// netdiscoLogin simula o login do Netdisco: POST /login com Basic devolve
// uma chave nova, que vale por validFor requisições.
type netdiscoLogin struct {
	validFor int64
	logins   atomic.Int64
	mu       sync.Mutex
	uses     map[string]int64
	always   bool        // recusa toda chave (Netdisco sempre 401)
	authDown atomic.Bool // backend de autenticação fora: todo login é recusado
}

func (n *netdiscoLogin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/login" {
		u, p, ok := r.BasicAuth()
		if r.Method != http.MethodPost || !ok || u != "leitura" || p != senha || n.authDown.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Authentication failed"}`))
			return
		}
		k := fmt.Sprintf("chave-%d", n.logins.Add(1))
		n.mu.Lock()
		n.uses[k] = 0
		n.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"api_key":%q}`, k)
		return
	}
	n.mu.Lock()
	k := r.Header.Get("Authorization")
	used, known := n.uses[k]
	if known {
		n.uses[k] = used + 1
	}
	n.mu.Unlock()
	if !known || used >= n.validFor || n.always {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid or expired token","return_url":"/"}`))
		return
	}
	_, _ = w.Write([]byte(`{}`))
}

func loginClient(t *testing.T, n *netdiscoLogin, pw string) *Client {
	t.Helper()
	n.uses = map[string]int64{}
	srv := httptest.NewServer(n)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, config.API{Concurrency: 4, Timeout: limites.Timeout}, Credentials{Username: "leitura", Password: config.NewSecret(pw)})
	require.NoError(t, err)
	return c
}

func TestLoginRenovaAChaveQuandoExpira(t *testing.T) {
	n := &netdiscoLogin{validFor: 2}
	c := loginClient(t, n, senha)
	ctx := context.Background()
	agora := time.Now()
	c.auth.(*loginKey).now = func() time.Time { return agora }
	for range 5 {
		require.NoError(t, c.Ping(ctx))
		agora = agora.Add(renewInterval) // a chave expira bem depois do login
	}
	// 5 leituras com chaves de 2 usos: login inicial + 2 renovações.
	assert.Equal(t, int64(3), n.logins.Load())
}

func TestR12_LoginUnicoComRequisicoesSimultaneas(t *testing.T) {
	n := &netdiscoLogin{validFor: 1000}
	c := loginClient(t, n, senha)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { assert.NoError(t, c.Ping(context.Background())) })
	}
	wg.Wait()
	assert.Equal(t, int64(1), n.logins.Load())
}

func TestR10_SenhaRecusadaNaoRepeteLoginNemApareceNoErro(t *testing.T) {
	n := &netdiscoLogin{validFor: 10}
	c := loginClient(t, n, senha+"-errada")
	ctx := context.Background()
	err := c.Ping(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "POST /login: HTTP 401: usuário ou senha recusados")
	assert.NotContains(t, err.Error(), senha)
	_, err = c.Devices(ctx)
	require.Error(t, err)
	assert.Equal(t, int64(0), n.logins.Load())
	n.mu.Lock()
	defer n.mu.Unlock()
	assert.Empty(t, n.uses, "nenhuma leitura sem chave")
}

func TestR12_LoginSegundaRecusaNaoViraLaco(t *testing.T) {
	n := &netdiscoLogin{validFor: 10, always: true}
	c := loginClient(t, n, senha)
	agora := time.Now()
	c.auth.(*loginKey).now = func() time.Time { return agora }

	// Recusa logo depois do login: não é expiração, sem novo login.
	err := c.Ping(context.Background())
	require.ErrorContains(t, err, "HTTP 401")
	require.ErrorContains(t, err, "sem novo login")
	assert.NotContains(t, err.Error(), "chave-")
	for range 20 {
		require.ErrorContains(t, c.Ping(context.Background()), "HTTP 401")
	}
	assert.Equal(t, int64(1), n.logins.Load(), "sem rajada de logins (R12)")

	// Passado o intervalo, uma recusa renova uma vez, e a segunda vira erro.
	agora = agora.Add(renewInterval + time.Second)
	require.ErrorContains(t, c.Ping(context.Background()), "HTTP 401")
	assert.Equal(t, int64(2), n.logins.Load())

	// A chave atual continua valendo para as rotas que aceitam o usuário.
	n.always = false
	require.NoError(t, c.Ping(context.Background()))
	assert.Equal(t, int64(2), n.logins.Load())
}

func TestLoginLentoRespeitaOPrazoDeQuemEspera(t *testing.T) {
	release := make(chan struct{})
	var logins atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			logins.Add(1)
			<-release
			_, _ = w.Write([]byte(`{"api_key":"k1"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	c, err := NewClient(srv.URL, limites, Credentials{Username: "leitura", Password: config.NewSecret(senha)})
	require.NoError(t, err)

	// Quem espera mais fica com a chave quando o login terminar.
	done := make(chan error, 1)
	go func() { done <- c.Ping(context.Background()) }()
	require.Eventually(t, func() bool { return logins.Load() == 1 }, time.Second, 5*time.Millisecond)

	// Um prazo curto (o /readyz) desiste sozinho, sem derrubar o login.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	require.ErrorIs(t, c.Ping(ctx), context.DeadlineExceeded)
	assert.Less(t, time.Since(start), time.Second)

	close(release)
	require.NoError(t, <-done)
	assert.Equal(t, int64(1), logins.Load(), "um login só")
}

func TestChaveFixaRecusadaNaoTentaLogin(t *testing.T) {
	n := &netdiscoLogin{validFor: 10}
	n.uses = map[string]int64{}
	srv := httptest.NewServer(n)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, limites, Credentials{Token: config.NewSecret("chave-velha")})
	require.NoError(t, err)
	err = c.Ping(context.Background())
	require.ErrorContains(t, err, "invalid or expired token")
	assert.Equal(t, int64(0), n.logins.Load())
}

func TestR12_LoginFalhoEsperaParaTentarDeNovo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			_, _ = w.Write([]byte(`{"outra":"coisa"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, limites, Credentials{Username: "leitura", Password: config.NewSecret(senha)})
	require.NoError(t, err)
	require.ErrorContains(t, c.Ping(context.Background()), "resposta sem api_key")

	// Erro de servidor no login: nova tentativa só depois de retryCooldown.
	var calls atomic.Int64
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv2.Close)
	c, err = NewClient(srv2.URL, limites, Credentials{Username: "leitura", Password: config.NewSecret(senha)})
	require.NoError(t, err)
	l := c.auth.(*loginKey)
	agora := time.Now()
	l.now = func() time.Time { return agora }
	require.ErrorContains(t, c.Ping(context.Background()), "HTTP 502")
	for range 10 {
		require.ErrorContains(t, c.Ping(context.Background()), "HTTP 502")
	}
	assert.Equal(t, int64(1), calls.Load(), "sem rajada de logins (R12)")
	agora = agora.Add(retryCooldown + time.Second)
	require.Error(t, c.Ping(context.Background()))
	assert.Equal(t, int64(2), calls.Load())
}

func TestR12_LoginRecusadoTentaDeNovoDepoisDoIntervalo(t *testing.T) {
	n := &netdiscoLogin{validFor: 10}
	n.uses = map[string]int64{}
	srv := httptest.NewServer(n)
	t.Cleanup(srv.Close)
	n.authDown.Store(true)
	c, err := NewClient(srv.URL, limites, Credentials{Username: "leitura", Password: config.NewSecret(senha)})
	require.NoError(t, err)
	l := c.auth.(*loginKey)
	agora := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return agora }

	require.Error(t, c.Ping(context.Background()))
	n.authDown.Store(false) // backend de autenticação voltou
	agora = agora.Add(rejectCooldown - time.Second)
	require.Error(t, c.Ping(context.Background()), "ainda no intervalo: não tenta")
	assert.Equal(t, int64(0), n.logins.Load())
	agora = agora.Add(2 * time.Second)
	require.NoError(t, c.Ping(context.Background()))
	assert.Equal(t, int64(1), n.logins.Load())
}

func TestNewClientSemCredencial(t *testing.T) {
	_, err := NewClient("http://netdisco.exemplo", limites, Credentials{})
	require.ErrorContains(t, err, "informe a chave de API ou usuário e senha")
}

func TestRenovacaoQueFalhaMantemAChaveAntiga(t *testing.T) {
	var logins atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/login":
			if logins.Add(1) > 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`{"api_key":"k1"}`))
		case r.URL.Path == "/api/v1/proibida":
			w.WriteHeader(http.StatusUnauthorized)
		case r.Header.Get("Authorization") == "k1":
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, limites, Credentials{Username: "leitura", Password: config.NewSecret(senha)})
	require.NoError(t, err)
	agora := time.Now()
	c.auth.(*loginKey).now = func() time.Time { return agora }
	ctx := context.Background()
	require.NoError(t, c.Ping(ctx))

	// Rota proibida depois do intervalo: tenta renovar, o login falha (502).
	agora = agora.Add(renewInterval + time.Second)
	var v any
	err = c.get(ctx, c.api, "/api/v1/proibida", nil, &v)
	require.ErrorContains(t, err, "HTTP 401")
	require.ErrorContains(t, err, "HTTP 502")
	// As rotas permitidas seguem com a chave antiga.
	require.NoError(t, c.Ping(ctx))
	assert.Equal(t, int64(2), logins.Load())
}
