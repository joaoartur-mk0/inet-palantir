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
	"github.com/stretchr/testify/require"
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
	resp := runChecks(context.Background(), []Checker{slowCheck{}, fakeCheck{name: "rapido"}})
	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, "fail", resp.Status)
	assert.False(t, resp.Checks["lento"].OK)
	assert.True(t, resp.Checks["rapido"].OK)
}

func TestHTTPChecker(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized) // sem token ainda é "acessível"
	}))
	defer ok.Close()
	erro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer erro.Close()
	fechado := httptest.NewServer(http.NotFoundHandler())
	fechado.Close()

	client := &http.Client{Timeout: time.Second}
	require.NoError(t, HTTPChecker{CheckName: "netbox", URL: ok.URL, Client: client}.Check(t.Context()))

	err := HTTPChecker{CheckName: "netdisco", URL: erro.URL, Client: client}.Check(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "respondeu 502")

	err = HTTPChecker{CheckName: "librenms", URL: fechado.URL, Client: client}.Check(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "librenms inacessível")
}
