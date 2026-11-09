package fakes

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Na 0.1 os fakes só respondem na URL base, o suficiente para o /readyz do
// Palantir. As respostas da API, montadas a partir de testdata/, entram na
// 0.2 junto com os clientes de cada ferramenta (contratos em docs/apis/).

// NewNetdisco devolve o handler falso do Netdisco.
func NewNetdisco() http.Handler { return base("netdisco") }

// NewLibreNMS devolve o handler falso do LibreNMS.
func NewLibreNMS() http.Handler { return base("librenms") }

func base(name string) http.Handler {
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"fake": name})
	})
	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"fake": name, "erro": "rota não simulada"})
	})
	return r
}
