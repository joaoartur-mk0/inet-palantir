package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFuncCheckerRepassaNomeEErro(t *testing.T) {
	falha := errors.New("netdisco: GET /api/v1/statistics: HTTP 401")
	c := FuncChecker{CheckName: "netdisco", Fn: func(context.Context) error { return falha }}
	assert.Equal(t, "netdisco", c.Name())
	assert.ErrorIs(t, c.Check(t.Context()), falha)
}

type countCheck struct{ n int }

func (c *countCheck) Name() string                { return "contador" }
func (c *countCheck) Check(context.Context) error { c.n++; return nil }

func TestCachedCheckerReusaResultadoDentroDoTTL(t *testing.T) {
	inner := &countCheck{}
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	c := NewCachedChecker(inner, 10*time.Second)
	c.now = func() time.Time { return now }

	require.NoError(t, c.Check(t.Context()))
	require.NoError(t, c.Check(t.Context()))
	assert.Equal(t, 1, inner.n, "segunda chamada vem do cache")
	assert.Equal(t, "contador", c.Name())

	now = now.Add(11 * time.Second)
	require.NoError(t, c.Check(t.Context()))
	assert.Equal(t, 2, inner.n, "TTL vencido consulta de novo")
}

func TestRecoveryRegistraPanicoEmJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	r := NewRouter(slog.New(slog.NewJSONHandler(&buf, nil)))
	r.GET("/panico", func(*gin.Context) { panic("falha simulada") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/panico", nil))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	var line map[string]any
	require.NoError(t, json.Unmarshal(bytes.SplitN(buf.Bytes(), []byte("\n"), 2)[0], &line), buf.String())
	assert.Equal(t, "pânico em handler http", line["msg"])
	assert.Equal(t, "falha simulada", line["erro"])
}
