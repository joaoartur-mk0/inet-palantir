package fakes

import (
	"cmp"
	"io/fs"
	"net/http"
	"path"
	"slices"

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
		IP   string `json:"ip"`
		Name string `json:"name"`
		DNS  any    `json:"dns"`
	}
	var list []summary
	for _, l := range labels {
		d, _ := details[l].(map[string]any)
		ip := str(d["ip"])
		if ip == "" {
			continue
		}
		byIP[ip] = l
		list = append(list, summary{IP: ip, Name: str(d["name"]), DNS: d["dns"]})
	}
	slices.SortFunc(list, func(a, b summary) int { return cmp.Compare(a.IP, b.IP) })

	bad := gin.H{"error": "Bad Device or Port", "return_url": "/"}
	api := r.Group("/api/v1", requireAuth(gin.H{"error": "Authentication required", "return_url": "/"}))
	api.GET("/statistics", func(c *gin.Context) { serveFile(c, sub, "statistics.json", bad) })
	api.GET("/search/device", func(c *gin.Context) { c.JSON(http.StatusOK, page(c, list)) })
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
