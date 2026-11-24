package fakes

import (
	"encoding/json"
	"io"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
)

// WritesPath lista as gravações recebidas pelo fake (para o make
// docker-test conferir o provisionamento). Sem autenticação: só existe nos
// fakes locais.
const WritesPath = "/_fake/writes"

// Write é uma gravação recebida pelo fake. Campos de segredo (community)
// não são guardados (R10).
type Write struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   any    `json:"body,omitempty"`
}

// maxWrites limita as gravações guardadas pelo fake.
const maxWrites = 1000

// writeLog guarda as gravações do fake, em memória.
type writeLog struct {
	mu   sync.Mutex
	list []Write
}

func (w *writeLog) record(c *gin.Context) any {
	raw, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	var body any
	_ = json.Unmarshal(raw, &body)
	if m, ok := body.(map[string]any); ok {
		if _, has := m["community"]; has {
			m["community"] = "[segredo]"
		}
	}
	w.mu.Lock()
	w.list = append(w.list, Write{Method: c.Request.Method, Path: c.Request.URL.Path, Body: body})
	if len(w.list) > maxWrites {
		w.list = w.list[len(w.list)-maxWrites:] // só as mais recentes
	}
	w.mu.Unlock()
	return body
}

func (w *writeLog) register(r *gin.Engine) {
	r.GET(WritesPath, func(c *gin.Context) {
		w.mu.Lock()
		defer w.mu.Unlock()
		c.JSON(http.StatusOK, gin.H{"count": len(w.list), "writes": append([]Write{}, w.list...)})
	})
}
