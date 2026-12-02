package api

import (
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// Role é o papel do usuário no portal (desenvolvimento.md, seção 6.3).
type Role int

// Papéis do portal: viewer consulta; approver também aprova, marca exceção,
// roda o reconcile e troca credenciais.
const (
	RoleViewer Role = iota + 1
	RoleApprover
)

func (r Role) String() string {
	if r == RoleApprover {
		return "approver"
	}
	return "viewer"
}

// AuthConfig configura a autenticação do portal: pelo proxy reverso
// (padrão) ou, com BasicUsers, pelo próprio Palantir.
type AuthConfig struct {
	// Sources são as origens aceitas (a rede do NOC); vazio aceita todas.
	Sources []netip.Prefix
	// TrustedProxies são os proxies de onde o cabeçalho do usuário vale.
	TrustedProxies []netip.Prefix
	UserHeader     string
	Approvers      []string
	// DevUser é o usuário sem proxy (só env: local, validado na config).
	DevUser string
	// BasicUsers liga o login próprio (portal.auth.mode: basic): usuário →
	// hash bcrypt da senha. Nesse modo, UserHeader e DevUser são ignorados.
	BasicUsers map[string][]byte
	Log        *slog.Logger
}

// Chaves do usuário no contexto do Gin.
const (
	ctxUser = "portal.user"
	ctxRole = "portal.role"
)

// Authenticate confere a origem e lê o usuário que o proxy repassa. O
// cabeçalho só vale numa conexão vinda de um proxy confiável: de qualquer
// outro endereço ele é ignorado, e um cliente não se passa por outro
// usuário. Sem usuário: 401. Origem fora de Sources: 403.
func Authenticate(ac AuthConfig) gin.HandlerFunc {
	var basic *basicAuth
	if len(ac.BasicUsers) > 0 {
		basic = newBasicAuth(ac.BasicUsers)
	}
	return func(c *gin.Context) {
		reject := func(code int, motivo string) {
			ac.Log.WarnContext(c.Request.Context(), "acesso ao portal recusado", "motivo", motivo, "origem", c.ClientIP(), "rota", c.FullPath())
			c.AbortWithStatus(code)
		}
		origin, err := netip.ParseAddr(c.ClientIP())
		if err != nil || (len(ac.Sources) > 0 && !inPrefixes(ac.Sources, origin.Unmap())) {
			reject(http.StatusForbidden, "origem fora de portal.sources")
			return
		}
		var user string
		switch {
		case basic != nil:
			var ok bool
			if user, ok = basic.login(c, reject); !ok {
				return
			}
		default:
			if peer, err := netip.ParseAddr(c.RemoteIP()); err == nil && inPrefixes(ac.TrustedProxies, peer.Unmap()) {
				user = strings.TrimSpace(c.GetHeader(ac.UserHeader))
			}
			if user == "" {
				user = ac.DevUser
			}
			if user == "" || len(user) > 128 || strings.ContainsAny(user, "\r\n") {
				reject(http.StatusUnauthorized, "sem usuário autenticado pelo proxy")
				return
			}
		}
		role := RoleViewer
		if slices.ContainsFunc(ac.Approvers, func(a string) bool { return strings.TrimSpace(a) == user }) {
			role = RoleApprover
		}
		c.Set(ctxUser, user)
		c.Set(ctxRole, role)
		c.Next()
	}
}

// RequireApprover recusa (403) quem não é approver.
func RequireApprover() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, role := CurrentUser(c); role != RoleApprover {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	}
}

// CurrentUser devolve o usuário autenticado e o papel dele.
func CurrentUser(c *gin.Context) (string, Role) {
	return c.GetString(ctxUser), c.MustGet(ctxRole).(Role)
}

func inPrefixes(ps []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(ps, func(p netip.Prefix) bool { return p.Contains(a) })
}
