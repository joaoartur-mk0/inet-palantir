package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// CheckTimeout é o tempo máximo de cada verificação do /readyz.
const CheckTimeout = 5 * time.Second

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
}

// ReadyResponse é o corpo do /readyz.
type ReadyResponse struct {
	Status string                 `json:"status"` // ok | fail
	Checks map[string]CheckResult `json:"checks"`
}

// RegisterHealth registra /healthz (processo de pé) e /readyz (dependências
// acessíveis). O /readyz responde 503 se qualquer verificação falhar.
func RegisterHealth(r gin.IRoutes, checks []Checker) {
	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/readyz", func(c *gin.Context) {
		resp := runChecks(c.Request.Context(), checks)
		code := http.StatusOK
		if resp.Status != "ok" {
			code = http.StatusServiceUnavailable
		}
		c.JSON(code, resp)
	})
}

// runChecks executa as verificações em paralelo, cada uma com CheckTimeout.
func runChecks(ctx context.Context, checks []Checker) ReadyResponse {
	resp := ReadyResponse{Status: "ok", Checks: make(map[string]CheckResult, len(checks))}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, ch := range checks {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
			defer cancel()
			start := time.Now()
			err := ch.Check(cctx)
			res := CheckResult{OK: err == nil, LatencyMS: time.Since(start).Milliseconds()}
			if err != nil {
				res.Error = err.Error()
			}
			mu.Lock()
			resp.Checks[ch.Name()] = res
			if err != nil {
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

// NewRouter cria o roteador Gin com recuperação de pânico e log de requisições.
func NewRouter(log *slog.Logger) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery(), RequestLogger(log))
	return r
}
