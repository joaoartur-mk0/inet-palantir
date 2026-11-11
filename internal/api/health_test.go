package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

type fakeCheck struct {
	name string
	err  error
}

func (f fakeCheck) Name() string                  { return f.name }
func (f fakeCheck) Check(_ context.Context) error { return f.err }

func get(t *testing.T, checks []Checker, path string) (int, ReadyResponse) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHealth(r, checks)
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	r.ServeHTTP(w, req)
	var body ReadyResponse
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func TestHealthzSempreOK(t *testing.T) {
	code, body := get(t, []Checker{fakeCheck{"database", errors.New("fora")}}, "/healthz")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "ok", body.Status)
}

func TestReadyzOKComTudoDePe(t *testing.T) {
	code, body := get(t, []Checker{
		fakeCheck{name: "database"}, fakeCheck{name: "netbox"},
		fakeCheck{name: "netdisco"}, fakeCheck{name: "librenms"},
	}, "/readyz")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "ok", body.Status)
	assert.Len(t, body.Checks, 4)
}

func TestReadyzFalhaComBancoOuFonteFora(t *testing.T) {
	for _, fora := range []string{"database", "netbox", "netdisco", "librenms"} {
		t.Run(fora, func(t *testing.T) {
			var checks []Checker
			for _, n := range []string{"database", "netbox", "netdisco", "librenms"} {
				var err error
				if n == fora {
					err = errors.New("inacessível")
				}
				checks = append(checks, fakeCheck{name: n, err: err})
			}
			code, body := get(t, checks, "/readyz")
			assert.Equal(t, http.StatusServiceUnavailable, code)
			assert.Equal(t, "fail", body.Status)
			assert.False(t, body.Checks[fora].OK)
			assert.Equal(t, "inacessível", body.Checks[fora].Error)
		})
	}
}

type slowCheck struct{}

func (slowCheck) Name() string { return "lento" }
func (slowCheck) Check(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestRunChecksRespeitaTimeoutDeCadaVerificacao(t *testing.T) {
	old := checkTimeout
	checkTimeout = 50 * time.Millisecond
	defer func() { checkTimeout = old }()
	start := time.Now()
	// Contexto pai sem prazo: só o prazo por verificação pode encerrar a lenta.
	resp := runChecks(context.Background(), []Checker{slowCheck{}, fakeCheck{name: "rapido"}}, false)
	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, "fail", resp.Status)
	assert.False(t, resp.Checks["lento"].OK)
	assert.True(t, resp.Checks["rapido"].OK)
}

func TestReadyzFerramentaForaNaoDerrubaSemStrict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHealth(r, []Checker{fakeCheck{name: "database"}, Optional(fakeCheck{name: "netdisco", err: errors.New("fora")})})

	get := func(target string) (int, ReadyResponse) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
		var body ReadyResponse
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body
	}
	code, body := get("/readyz")
	assert.Equal(t, http.StatusOK, code, "o deploy não reverte por ferramenta externa fora")
	assert.False(t, body.Checks["netdisco"].OK)
	assert.True(t, body.Checks["netdisco"].Optional)
	assert.False(t, body.Checks["database"].Optional)

	code, _ = get("/readyz?strict=1")
	assert.Equal(t, http.StatusServiceUnavailable, code, "monitoramento vê a falha")
}
