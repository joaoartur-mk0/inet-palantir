package fakes

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"
)

// Os fakes simulam as APIs do Netdisco e do LibreNMS no ambiente local e
// nos testes, servindo os fixtures anonimizados de testdata/ (contratos em
// docs/apis/). Leitura dos fixtures; as gravações do provisionamento (0.4)
// são aceitas, guardadas em memória e listadas em /_fake/writes. Outro
// método numa rota de leitura responde 405.

func newEngine(name string) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"fake": name})
	})
	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"fake": name, "erro": "rota não simulada"})
	})
	r.HandleMethodNotAllowed = true
	r.NoMethod(func(c *gin.Context) {
		c.JSON(http.StatusMethodNotAllowed, gin.H{"fake": name, "erro": "método não simulado"})
	})
	return r
}

// requireAuth recusa requisição sem cabeçalho Authorization, como as APIs reais.
func requireAuth(body gin.H) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, body)
			return
		}
		c.Next()
	}
}

// readJSON lê um fixture.
func readJSON(fsys fs.FS, name string) (any, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// serveFile responde com o fixture name ou, se não existir, com notFound.
func serveFile(c *gin.Context, fsys fs.FS, name string, notFound gin.H) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		c.JSON(http.StatusNotFound, notFound)
		return
	}
	c.Data(http.StatusOK, "application/json", b)
}

// sampleDevices devolve, para cada pasta de device em dir, o conteúdo de
// <pasta>/<file> e o nome da pasta, em ordem.
func sampleDevices(fsys fs.FS, dir, file string) (map[string]any, []string) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, nil
	}
	out := map[string]any{}
	var labels []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// fs.FS usa sempre "/": path.Join é o certo aqui, não filepath.Join.
		// nosemgrep: use-filepath-join
		v, err := readJSON(fsys, path.Join(dir, e.Name(), file))
		if err != nil {
			continue
		}
		out[e.Name()] = v
		labels = append(labels, e.Name())
	}
	slices.Sort(labels)
	return out, labels
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// page aplica limit/offset da query a uma lista.
func page[T any](c *gin.Context, items []T) []T {
	offset, _ := strconv.Atoi(c.Query("offset"))
	limit, err := strconv.Atoi(c.Query("limit"))
	if err != nil || limit <= 0 {
		limit = len(items)
	}
	offset = max(offset, 0)
	if offset >= len(items) {
		return []T{}
	}
	return items[offset:min(offset+limit, len(items))]
}
