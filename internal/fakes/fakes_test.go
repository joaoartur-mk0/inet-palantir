package fakes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var fixtures = os.DirFS("../../testdata")

func get(t *testing.T, h http.Handler, method, target string, auth bool) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	if auth {
		r.Header.Set("Authorization", "chave-ficticia")
	}
	h.ServeHTTP(w, r)
	return w
}

func TestFakesRespondemNaURLBase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for nome, h := range map[string]http.Handler{"netdisco": NewNetdisco(fixtures), "librenms": NewLibreNMS(fixtures)} {
		w := get(t, h, http.MethodGet, "/", false)
		assert.Equal(t, http.StatusOK, w.Code, nome)
		assert.Contains(t, w.Body.String(), nome)

		assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/rota/qualquer", true).Code, nome)
	}
}

func TestNetdiscoFakeServeFixtures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewNetdisco(fixtures)

	assert.Equal(t, http.StatusUnauthorized, get(t, h, http.MethodGet, "/api/v1/statistics", false).Code)
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/api/v1/statistics", true).Code)

	w := get(t, h, http.MethodGet, "/api/v1/search/device?limit=2&offset=0", true)
	require.Equal(t, http.StatusOK, w.Code)
	var first []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &first))
	require.Len(t, first, 2)
	w = get(t, h, http.MethodGet, "/api/v1/search/device?limit=2&offset=2", true)
	var second []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &second))
	require.Len(t, second, 1, "três devices na amostra")

	ip := first[0]["ip"].(string)
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/api/v1/object/device/"+ip, true).Code)
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/api/v1/object/device/"+ip+"/ports", true).Code)
	w = get(t, h, http.MethodGet, "/api/v1/object/device/"+ip+"/inexistente", true)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Bad Device or Port")
	assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/api/v1/object/device/192.0.2.250", true).Code)
}

func TestFakesSoDeLeitura(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for nome, h := range map[string]http.Handler{"netdisco": NewNetdisco(fixtures), "librenms": NewLibreNMS(fixtures)} {
		assert.Equal(t, http.StatusMethodNotAllowed, get(t, h, http.MethodPost, "/", true).Code, nome)
	}
}

func TestLibreNMSFakeServeFixtures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewLibreNMS(fixtures)

	w := get(t, h, http.MethodGet, "/api/v0/ping", false)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "Unauthenticated")
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/api/v0/ping", true).Code)

	w = get(t, h, http.MethodGet, "/api/v0/devices?type=all", true)
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Devices []map[string]any `json:"devices"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Devices, 3, "três devices na amostra")

	found404 := false
	for _, d := range list.Devices {
		id := str(d["device_id"])
		assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/api/v0/devices/"+id+"/ports", true).Code)
		assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/api/v0/inventory/"+id+"/all", true).Code)
		if get(t, h, http.MethodGet, "/api/v0/devices/"+id+"/links", true).Code == http.StatusNotFound {
			found404 = true
		}
	}
	assert.True(t, found404, "fixture de erro (device sem enlace) sai com 404")
	assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/api/v0/devices/9999/ports", true).Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/api/v0/devices/1/graphs", true).Code)
}

func TestNetdiscoFakeLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewNetdisco(fixtures)
	assert.Equal(t, http.StatusUnauthorized, get(t, h, http.MethodPost, "/login", false).Code)

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/login", nil)
	r.SetBasicAuth("leitura", "senha-ficticia")
	h.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code)
	var out struct {
		APIKey string `json:"api_key"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.NotEmpty(t, out.APIKey)
}
