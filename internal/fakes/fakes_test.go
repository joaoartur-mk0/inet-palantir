package fakes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestFakesRespondemNaURLBase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for nome, h := range map[string]http.Handler{"netdisco": NewNetdisco(), "librenms": NewLibreNMS()} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		assert.Equal(t, http.StatusOK, w.Code, nome)
		assert.Contains(t, w.Body.String(), nome)

		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/qualquer", nil))
		assert.Equal(t, http.StatusNotFound, w.Code, nome)
	}
}
