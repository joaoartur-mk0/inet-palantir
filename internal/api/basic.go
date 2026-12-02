package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// Login próprio do portal (portal.auth.mode: basic): o Palantir pede
// usuário e senha (HTTP Basic) e confere contra o hash bcrypt de
// portal_users. Sem proxy na frente, o cabeçalho do usuário é ignorado.

// Limites do login.
const (
	maxFailures    = 5               // senhas erradas por IP na janela
	failureWindow  = 5 * time.Minute // janela das tentativas e duração do bloqueio
	loginCacheTTL  = 5 * time.Minute // login conferido não refaz o bcrypt neste prazo
	maxTrackedIPs  = 10000           // limite da tabela de tentativas (R12)
	basicAuthRealm = `Basic realm="Palantir", charset="UTF-8"`
)

// dummyHash iguala o tempo de resposta de usuário inexistente ao de senha
// errada: um usuário que não existe também passa por um bcrypt. Criado só
// no primeiro uso, para não atrasar a partida dos comandos.
var dummyHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("palantir-usuario-inexistente"), 12)
	return h
})

type attempts struct {
	n            int
	first        time.Time
	blockedUntil time.Time
}

// basicAuth confere o login Basic; guarda as tentativas por IP e um cache
// dos logins conferidos (HMAC com chave aleatória do processo, nunca a
// senha).
type basicAuth struct {
	users map[string][]byte
	now   func() time.Time

	mu    sync.Mutex
	fails map[string]*attempts
	key   []byte
	ok    map[string]okLogin
}

type okLogin struct {
	mac     []byte
	expires time.Time
}

func newBasicAuth(users map[string][]byte) *basicAuth {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &basicAuth{users: users, now: time.Now, fails: map[string]*attempts{}, key: key, ok: map[string]okLogin{}}
}

func (b *basicAuth) mac(user, pw string) []byte {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte(user))
	m.Write([]byte{0})
	m.Write([]byte(pw))
	return m.Sum(nil)
}

// blocked informa se o IP está bloqueado por senhas erradas.
func (b *basicAuth) blocked(ip string) bool {
	return b.blockedFor(ip) > 0
}

// blockedFor é quanto falta do bloqueio do IP (zero: livre).
func (b *basicAuth) blockedFor(ip string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a, ok := b.fails[ip]; ok {
		return max(a.blockedUntil.Sub(b.now()), 0)
	}
	return 0
}

// fail registra uma senha errada do IP; na quinta da janela, bloqueia.
func (b *basicAuth) fail(ip string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if len(b.fails) >= maxTrackedIPs {
		for k, a := range b.fails {
			if now.Sub(a.first) > failureWindow && now.After(a.blockedUntil) {
				delete(b.fails, k)
			}
		}
	}
	a, ok := b.fails[ip]
	if !ok && len(b.fails) >= maxTrackedIPs {
		// Tabela cheia de IPs ainda na janela: sai o mais antigo que não
		// está bloqueado, para o IP novo continuar sendo contado.
		oldest := ""
		for k, x := range b.fails {
			if now.Before(x.blockedUntil) {
				continue
			}
			if oldest == "" || x.first.Before(b.fails[oldest].first) {
				oldest = k
			}
		}
		if oldest == "" {
			return // todos bloqueados: o IP novo espera alguém sair
		}
		delete(b.fails, oldest)
	}
	if !ok || now.Sub(a.first) > failureWindow {
		a = &attempts{first: now}
		b.fails[ip] = a
	}
	a.n++
	if a.n >= maxFailures {
		a.blockedUntil = now.Add(failureWindow)
	}
}

// check confere usuário e senha; true se valem.
func (b *basicAuth) check(ip, user, pw string) bool {
	mac := b.mac(user, pw)
	b.mu.Lock()
	cached, hit := b.ok[user]
	b.mu.Unlock()
	if hit && b.now().Before(cached.expires) && hmac.Equal(cached.mac, mac) {
		b.mu.Lock()
		delete(b.fails, ip)
		b.mu.Unlock()
		return true
	}
	hash, known := b.users[user]
	if !known {
		_ = bcrypt.CompareHashAndPassword(dummyHash(), []byte(pw))
		return false
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(pw)) != nil {
		return false
	}
	b.mu.Lock()
	b.ok[user] = okLogin{mac: mac, expires: b.now().Add(loginCacheTTL)}
	delete(b.fails, ip)
	b.mu.Unlock()
	return true
}

// login autentica a requisição; devolve o usuário ou responde e aborta.
func (b *basicAuth) login(c *gin.Context, reject func(code int, motivo string)) (string, bool) {
	ip := c.ClientIP()
	if wait := b.blockedFor(ip); wait > 0 {
		c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		reject(http.StatusTooManyRequests, "login bloqueado por senhas erradas")
		return "", false
	}
	user, pw, ok := c.Request.BasicAuth()
	if !ok {
		c.Header("WWW-Authenticate", basicAuthRealm)
		reject(http.StatusUnauthorized, "sem login")
		return "", false
	}
	if !b.check(ip, user, pw) {
		b.fail(ip)
		c.Header("WWW-Authenticate", basicAuthRealm)
		reject(http.StatusUnauthorized, "usuário ou senha incorretos")
		return "", false
	}
	return user, true
}
