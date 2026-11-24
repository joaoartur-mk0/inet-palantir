package fakes

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strconv"
	"sync"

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
	writes := &writeLog{}
	writes.register(r)
	var mu sync.Mutex
	nextID := 9000
	// find acha o device por device_id, hostname ou IP, como :hostname na
	// API real.
	find := func(key string) map[string]any {
		for _, d := range devices {
			dev, _ := d.(map[string]any)
			if str(dev["device_id"]) == key || str(dev["hostname"]) == key || str(dev["ip"]) == key {
				return dev
			}
		}
		return nil
	}
	api := r.Group("/api/v0", requireAuth(gin.H{"message": "Unauthenticated."}))
	api.GET("/ping", func(c *gin.Context) { serveLibre(c, sub, "ping.json", notFound) })
	api.GET("/devices", func(c *gin.Context) {
		mu.Lock()
		defer mu.Unlock()
		list := devices
		// type=ipv4/ipv6 com query filtra pelo IP, como list_devices.
		if t := c.Query("type"); (t == "ipv4" || t == "ipv6") && c.Query("query") != "" {
			list = nil
			for _, d := range devices {
				if dev, _ := d.(map[string]any); str(dev["ip"]) == c.Query("query") {
					list = append(list, d)
				}
			}
			if len(list) == 0 {
				c.JSON(http.StatusNotFound, gin.H{"status": "error", "message": "No devices found"})
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "count": len(list), "devices": list})
	})
	api.GET("/devices/:id", func(c *gin.Context) {
		mu.Lock()
		defer mu.Unlock()
		dev := find(c.Param("id"))
		if dev == nil {
			c.JSON(http.StatusNotFound, gin.H{"status": "error", "message": "Device " + c.Param("id") + " does not exist"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "devices": []any{dev}})
	})
	// Gravações do MonitorRegistry (0.4): registradas em /_fake/writes.
	api.POST("/devices", func(c *gin.Context) {
		body, _ := writes.record(c).(map[string]any)
		host := str(body["hostname"])
		mu.Lock()
		defer mu.Unlock()
		if host == "" || find(host) != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"status": "error", "message": "Already have device " + host})
			return
		}
		nextID++
		dev := map[string]any{"device_id": strconv.Itoa(nextID), "hostname": host, "ip": host, "sysName": str(body["display_template"]), "disabled": 0}
		devices = append(devices, dev)
		c.JSON(http.StatusOK, gin.H{"status": "ok", "message": "Device " + host + " (" + strconv.Itoa(nextID) + ") has been added successfully", "devices": []any{dev}})
	})
	api.PATCH("/devices/:id", func(c *gin.Context) {
		body, _ := writes.record(c).(map[string]any)
		mu.Lock()
		defer mu.Unlock()
		dev := find(c.Param("id"))
		if dev == nil {
			c.JSON(http.StatusNotFound, notFound)
			return
		}
		if f := str(body["field"]); f != "" {
			dev[f] = body["data"]
		}
		c.JSON(http.StatusOK, []any{gin.H{"status": "ok", "message": "Device " + str(body["field"]) + " has been updated"}})
	})
	api.DELETE("/devices/:id", func(c *gin.Context) {
		writes.record(c)
		mu.Lock()
		defer mu.Unlock()
		dev := find(c.Param("id"))
		if dev == nil {
			c.JSON(http.StatusNotFound, notFound)
			return
		}
		devices = slices.DeleteFunc(devices, func(d any) bool { m, _ := d.(map[string]any); return str(m["device_id"]) == str(dev["device_id"]) })
		c.JSON(http.StatusOK, gin.H{"status": "ok", "message": "Removed device " + str(dev["hostname"])})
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
