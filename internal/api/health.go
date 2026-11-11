package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// CheckTimeout é o tempo máximo de cada verificação do /readyz.
const CheckTimeout = 5 * time.Second

// checkTimeout é o prazo usado por runChecks (trocado só nos testes).
var checkTimeout = CheckTimeout

// Checker é uma dependência conferida pelo /readyz (banco, NetBox, Netdisco, LibreNMS).
type Checker interface {
	Name() string
	Check(ctx context.Context) error
}

// CheckResult é o resultado de uma verificação, como aparece no JSON do /readyz.
type CheckResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
	// Optional: a verificação aparece no JSON mas não derruba o status
	// (ferramentas externas), a não ser com ?strict=1.
	Optional bool `json:"optional,omitempty"`
}

// optionalChecker é uma verificação informativa (ver Optional).
type optionalChecker struct{ Checker }

func (optionalChecker) optional() bool { return true }

// Optional marca c como informativa: falha dela não deixa o serviço "não
// pronto". O deploy usa o /readyz e não pode reverter um binário saudável
// porque uma ferramenta externa está fora do ar.
func Optional(c Checker) Checker { return optionalChecker{c} }

func isOptional(c Checker) bool {
	o, ok := c.(interface{ optional() bool })
	return ok && o.optional()
}

// ReadyResponse é o corpo do /readyz.
type ReadyResponse struct {
	Status string                 `json:"status"` // ok | fail
	Checks map[string]CheckResult `json:"checks"`
}

// RegisterHealth registra /healthz (processo de pé) e /readyz. O /readyz
// responde 503 se uma verificação obrigatória falhar (banco e migrações);
// as opcionais (ferramentas externas) só aparecem no JSON. Com ?strict=1,
// qualquer falha dá 503 (para monitoramento).
func RegisterHealth(r gin.IRoutes, checks []Checker) {
	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/readyz", func(c *gin.Context) {
		resp := runChecks(c.Request.Context(), checks, c.Query("strict") == "1")
		code := http.StatusOK
		if resp.Status != "ok" {
			code = http.StatusServiceUnavailable
		}
		c.JSON(code, resp)
	})
}

// runChecks executa as verificações em paralelo, cada uma com checkTimeout.
func runChecks(ctx context.Context, checks []Checker, strict bool) ReadyResponse {
	resp := ReadyResponse{Status: "ok", Checks: make(map[string]CheckResult, len(checks))}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, ch := range checks {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			start := time.Now()
			err := ch.Check(cctx)
			res := CheckResult{OK: err == nil, LatencyMS: time.Since(start).Milliseconds(), Optional: isOptional(ch)}
			if err != nil {
				res.Error = err.Error()
			}
			mu.Lock()
			resp.Checks[ch.Name()] = res
			if err != nil && (strict || !res.Optional) {
				resp.Status = "fail"
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	return resp
}

// RequestLogger registra cada requisição em JSON (slog). /healthz e /readyz
// ficam em nível debug para não poluir o log com as sondas periódicas.
func RequestLogger(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		level := slog.LevelInfo
		if p := c.Request.URL.Path; p == "/healthz" || p == "/readyz" {
			level = slog.LevelDebug
		}
		log.Log(c.Request.Context(), level, "requisição http",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"latency_ms", time.Since(start).Milliseconds(),
		)
	}
}

// Recovery responde 500 a um pânico num handler e registra o pânico e a
// pilha numa linha JSON (slog), em vez do texto do gin.Recovery no stderr.
func Recovery(log *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, recovered any) {
		log.ErrorContext(c.Request.Context(), "pânico em handler http",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"erro", fmt.Sprint(recovered),
			"pilha", string(debug.Stack()),
		)
		c.AbortWithStatus(http.StatusInternalServerError)
	})
}

// NewRouter cria o roteador Gin com recuperação de pânico e log de requisições.
func NewRouter(log *slog.Logger) *gin.Engine {
	r := gin.New()
	r.Use(Recovery(log), RequestLogger(log))
	return r
}
