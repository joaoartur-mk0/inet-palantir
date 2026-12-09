package portal

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/export"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
)

// Tipos e extensões dos arquivos exportados (M6.3).
var exportTypes = map[string]string{
	".dot":    "text/vnd.graphviz; charset=utf-8",
	".drawio": "application/vnd.jgraph.mxfile; charset=utf-8",
}

// formatOf: extensão do arquivo -> formato do export.Render.
func formatOf(ext string) string { return strings.TrimPrefix(ext, ".") }

// splitExport separa "nome.ext" e confere a extensão.
func splitExport(file string) (name, ext string, ok bool) {
	for e := range exportTypes {
		if n, found := strings.CutSuffix(file, e); found && n != "" {
			return n, e, true
		}
	}
	return "", "", false
}

var unsafeFileChars = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// sendExport manda o arquivo como download, com um nome seguro (o site vem
// do NetBox e não entra cru no cabeçalho).
func (h *Handler) sendExport(c *gin.Context, g export.Graph, base, ext string) {
	body, err := export.Render(g, formatOf(ext))
	if err != nil {
		h.fail(c, "a exportação", err)
		return
	}
	name := strings.Trim(unsafeFileChars.ReplaceAllString(base, "-"), "-")
	if name == "" {
		name = "palantir"
	}
	c.Header("Content-Disposition", `attachment; filename="`+name+ext+`"`)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, exportTypes[ext], body)
}

// exportTopology: GET /export/topologia.{dot,drawio}?site=S (sem site, o
// primeiro POP; * para todos).
func (h *Handler) exportTopology(c *gin.Context) {
	name, ext, ok := splitExport(c.Param("file"))
	if !ok || name != "topologia" {
		c.String(http.StatusNotFound, "exportação desconhecida: use topologia.dot ou topologia.drawio")
		return
	}
	m, found, err := h.loadMap(c, mapSite(c))
	if err != nil {
		h.fail(c, "a topologia", err)
		return
	}
	if !found {
		c.String(http.StatusNotFound, "ainda não há foto da topologia: aguarde o próximo reconcile")
		return
	}
	if m.Site != "" && m.Site != topology.AllSites && !slices.Contains(m.Sites, m.Site) {
		c.String(http.StatusNotFound, "POP %q fora da foto da topologia", m.Site)
		return
	}
	base := "topologia-" + m.Site
	if m.Site == topology.AllSites {
		base = "topologia-todos"
	}
	h.sendExport(c, export.FromMap(m), base, ext)
}

// exportVLAN: GET /export/vlan/{id}.{dot,drawio}.
func (h *Handler) exportVLAN(c *gin.Context) {
	id, ext, ok := splitExport(c.Param("file"))
	if !ok {
		c.String(http.StatusNotFound, "exportação desconhecida: use <VID>.dot ou <VID>.drawio")
		return
	}
	p, _, err := h.loadVLAN(c, vlanGroup, id)
	if errors.Is(err, errNoVLAN) {
		c.String(http.StatusNotFound, "VLAN %q sem caminho gravado no último ciclo completo", id)
		return
	}
	if err != nil {
		h.fail(c, "o caminho da VLAN", err)
		return
	}
	h.sendExport(c, export.FromPath(p.Path), "vlan-"+strconv.Itoa(int(p.VLAN)), ext)
}
