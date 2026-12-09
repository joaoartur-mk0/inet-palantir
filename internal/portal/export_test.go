package portal

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func download(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := portalRouter(t, false)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.RemoteAddr = "10.0.0.9:4000"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestExportacaoDaTopologia(t *testing.T) {
	w := download(t, "/export/topologia.dot")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/vnd.graphviz; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Equal(t, `attachment; filename="topologia-pop-centro.dot"`, w.Header().Get("Content-Disposition"))
	assert.True(t, strings.HasPrefix(w.Body.String(), "graph "), w.Body.String())
	assert.Contains(t, w.Body.String(), "RB-CENTRO-01")

	w = download(t, "/export/topologia.drawio?site=*")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, `attachment; filename="topologia-todos.drawio"`, w.Header().Get("Content-Disposition"))
	assert.NoError(t, xml.Unmarshal(w.Body.Bytes(), new(struct{})), "draw.io é XML bem formado")

	for _, path := range []string{"/export/topologia.svg", "/export/topologia.dot?site=pop-sul", "/export/outra.dot", "/export/.dot"} {
		assert.Equal(t, http.StatusNotFound, download(t, path).Code, path)
	}
}

func TestExportacaoDaVLAN(t *testing.T) {
	w := download(t, "/export/vlan/10.dot")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, `attachment; filename="vlan-10.dot"`, w.Header().Get("Content-Disposition"))
	assert.True(t, strings.HasPrefix(w.Body.String(), "digraph "), w.Body.String())
	assert.Contains(t, w.Body.String(), "SW-CENTRO-01")

	w = download(t, "/export/vlan/20.drawio")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/vnd.jgraph.mxfile; charset=utf-8", w.Header().Get("Content-Type"))
	assert.NotContains(t, w.Body.String(), "<b>", "nome da VLAN escapado no XML")
	assert.NoError(t, xml.Unmarshal(w.Body.Bytes(), new(struct{})))

	for _, path := range []string{"/export/vlan/99.dot", "/export/vlan/abc.dot", "/export/vlan/10.svg", "/export/vlan/0.drawio"} {
		assert.Equal(t, http.StatusNotFound, download(t, path).Code, path)
	}
}

func TestNomeDoArquivoExportadoESeguro(t *testing.T) {
	assert.Equal(t, "topologia-pop-x-y", strings.Trim(unsafeFileChars.ReplaceAllString(`topologia-pop"x\y`, "-"), "-"))
}
