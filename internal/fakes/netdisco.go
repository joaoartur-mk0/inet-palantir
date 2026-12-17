package fakes

import (
	"cmp"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

// NewNetdisco devolve o Netdisco falso, servindo os fixtures de
// <fixtures>/netdisco (testdata/README.md). Rotas: docs/apis/netdisco.
func NewNetdisco(fixtures fs.FS) http.Handler {
	r := newEngine("netdisco")
	sub, err := fs.Sub(fixtures, "netdisco")
	if err != nil {
		return r
	}

	details, labels := sampleDevices(sub, ".", "device.json")
	byIP := map[string]string{}
	type summary struct {
		IP     string `json:"ip"`
		Name   string `json:"name"`
		DNS    any    `json:"dns"`
		OS     any    `json:"os"`
		OSVer  any    `json:"os_ver"`
		Vendor any    `json:"vendor"`
		Model  any    `json:"model"`
	}
	var list []summary
	aliases := map[string]string{} // alias → IP canônico (device_ips.json)
	for _, l := range labels {
		d, _ := details[l].(map[string]any)
		ip := str(d["ip"])
		if ip == "" {
			continue
		}
		byIP[ip] = l
		if b, err := fs.ReadFile(sub, path.Join(l, "device_ips.json")); err == nil {
			var rows []map[string]any
			if json.Unmarshal(b, &rows) == nil {
				for _, r := range rows {
					if a := str(r["alias"]); a != "" {
						aliases[a] = ip
					}
				}
			}
		}
		list = append(list, summary{IP: ip, Name: str(d["name"]), DNS: d["dns"], OS: d["os"], OSVer: d["os_ver"], Vendor: d["vendor"], Model: d["model"]})
	}
	slices.SortFunc(list, func(a, b summary) int { return cmp.Compare(a.IP, b.IP) })

	bad := gin.H{"error": "Bad Device or Port", "return_url": "/"}
	// Login (netdisco.auth: login): qualquer usuário e senha em HTTP Basic
	// recebem uma chave nova. A chave não expira no fake; a renovação é
	// testada em internal/sources/netdisco.
	var logins atomic.Int64
	r.POST("/login", func(c *gin.Context) {
		if _, _, ok := c.Request.BasicAuth(); !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"api_key": "chave-do-fake-" + strconv.FormatInt(logins.Add(1), 10)})
	})
	api := r.Group("/api/v1", requireAuth(gin.H{"error": "Authentication required", "return_url": "/"}))
	// Fila de jobs (0.4): os jobs pedidos ficam queued, registrados em
	// /_fake/writes; o fake não descobre nada.
	writes := &writeLog{}
	writes.register(r)
	var qmu sync.Mutex
	var queue []gin.H
	api.POST("/queue/jobs", func(c *gin.Context) {
		jobs, _ := writes.record(c).([]any)
		qmu.Lock()
		defer qmu.Unlock()
		for _, j := range jobs {
			m, _ := j.(map[string]any)
			queue = append(queue, gin.H{"job": len(queue) + 1, "action": str(m["action"]), "device": str(m["device"]), "status": "queued", "log": ""})
		}
		c.JSON(http.StatusOK, gin.H{})
	})
	api.GET("/queue/jobs", func(c *gin.Context) {
		qmu.Lock()
		defer qmu.Unlock()
		out := []gin.H{}
		for i := len(queue) - 1; i >= 0; i-- {
			j := queue[i]
			if (c.Query("device") == "" || j["device"] == c.Query("device")) && (c.Query("action") == "" || j["action"] == c.Query("action")) &&
				(c.Query("status") == "" || j["status"] == c.Query("status")) {
				out = append(out, j)
			}
		}
		c.JSON(http.StatusOK, out)
	})
	api.GET("/statistics", func(c *gin.Context) { serveFile(c, sub, "statistics.json", bad) })
	api.GET("/search/device", func(c *gin.Context) {
		ip := c.Query("ip")
		if ip == "" {
			c.JSON(http.StatusOK, page(c, list))
			return
		}
		// Filtro ip: o device com o IP numa interface (canônico ou alias).
		out := []summary{}
		for _, d := range list {
			if d.IP == ip || aliases[ip] == d.IP {
				out = append(out, d)
			}
		}
		c.JSON(http.StatusOK, out)
	})
	api.GET("/object/device/:ip", func(c *gin.Context) {
		label, ok := byIP[c.Param("ip")]
		if !ok {
			c.JSON(http.StatusNotFound, bad)
			return
		}
		serveFile(c, sub, path.Join(label, "device.json"), bad)
	})
	api.GET("/object/device/:ip/:what", func(c *gin.Context) {
		label, ok := byIP[c.Param("ip")]
		if !ok {
			c.JSON(http.StatusNotFound, bad)
			return
		}
		serveFile(c, sub, path.Join(label, c.Param("what")+".json"), bad)
	})
	return r
}
