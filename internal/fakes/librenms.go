package fakes

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"path"

	"github.com/gin-gonic/gin"
)

// NewLibreNMS devolve o LibreNMS falso, servindo os fixtures de
// <fixtures>/librenms (testdata/README.md). Rotas: docs/apis/librenms.
func NewLibreNMS(fixtures fs.FS) http.Handler {
	r := newEngine("librenms")
	sub, err := fs.Sub(fixtures, "librenms")
	if err != nil {
		return r
	}

	details, labels := sampleDevices(sub, ".", "device.json")
	byID := map[string]string{}
	var devices []any
	for _, l := range labels {
		d, _ := details[l].(map[string]any)
		list, _ := d["devices"].([]any)
		if len(list) == 0 {
			continue
		}
		dev, _ := list[0].(map[string]any)
		if id := str(dev["device_id"]); id != "" {
			byID[id] = l
			devices = append(devices, dev)
		}
	}

	notFound := gin.H{"status": "error", "message": "Device does not exist"}
	api := r.Group("/api/v0", requireAuth(gin.H{"message": "Unauthenticated."}))
	api.GET("/ping", func(c *gin.Context) { serveLibre(c, sub, "ping.json", notFound) })
	api.GET("/devices", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "count": len(devices), "devices": devices})
	})
	routes := map[string]string{
		"ports": "ports.json", "vlans": "vlans.json", "links": "links.json", "ip": "ip.json",
		"port_stack": "port_stack.json", "transceivers": "transceivers.json",
	}
	api.GET("/devices/:id/:what", func(c *gin.Context) {
		label, ok := byID[c.Param("id")]
		file, known := routes[c.Param("what")]
		if !ok || !known {
			c.JSON(http.StatusNotFound, notFound)
			return
		}
		serveLibre(c, sub, path.Join(label, file), notFound)
	})
	api.GET("/inventory/:id/all", func(c *gin.Context) {
		label, ok := byID[c.Param("id")]
		if !ok {
			c.JSON(http.StatusNotFound, notFound)
			return
		}
		serveLibre(c, sub, path.Join(label, "inventory.json"), notFound)
	})
	return r
}

// serveLibre serve o fixture; os que guardam uma resposta de erro do
// LibreNMS ({"status": "error"}) saem com 404, como na API real.
func serveLibre(c *gin.Context, fsys fs.FS, name string, notFound gin.H) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		c.JSON(http.StatusNotFound, notFound)
		return
	}
	var env struct {
		Status string `json:"status"`
	}
	status := http.StatusOK
	if json.Unmarshal(b, &env) == nil && env.Status == "error" {
		status = http.StatusNotFound
	}
	c.Data(status, "application/json", b)
}
