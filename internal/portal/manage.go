package portal

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/gin-gonic/gin"
)

// Manage é a área de gerência do portal (approver): estado das fontes,
// reconcile sob demanda e troca de credenciais (fase 4 da M4.2).
type Manage struct {
	// csrfKey assina os tokens CSRF; aleatória a cada início do serve.
	csrfKey []byte
}

// csrfToken é o token CSRF do usuário: HMAC do usuário com a chave do
// processo. Vai no cabeçalho X-CSRF-Token de toda requisição do htmx.
func (m *Manage) csrfToken(user string) string {
	mac := hmac.New(sha256.New, m.csrfKey)
	mac.Write([]byte(user))
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *Manage) register(*gin.RouterGroup, *Handler) {}
