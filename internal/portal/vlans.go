package portal

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// vlanGroup é o único grupo de VLAN calculado (vlan_paths.vlan_group).
const vlanGroup = "global"

// statusLabels são os status dos caminhos de VLAN em português, na ordem do
// filtro da página.
var statusLabels = []struct{ Status, Label string }{
	{string(vlanpath.StatusComplete), "completo"},
	{string(vlanpath.StatusPartial), "parcial"},
	{string(vlanpath.StatusBroken), "quebrado"},
	{string(vlanpath.StatusMultiOrigin), "várias origens"},
	{string(vlanpath.StatusNoOrigin), "sem origem"},
}

func vlanStatusLabel(s vlanpath.Status) string {
	for _, l := range statusLabels {
		if l.Status == string(s) {
			return l.Label
		}
	}
	return string(s)
}

// storedPath é um caminho de VLAN lido de vlan_paths: o detail com os
// passos de volta no lugar.
type storedPath struct {
	vlanpath.Path
	ComputedAt time.Time `json:"computed_at"`
}

func decodePath(hops, detail []byte, at time.Time) (storedPath, error) {
	p, err := vlanpath.DecodeStored(hops, detail)
	return storedPath{Path: p, ComputedAt: at.UTC()}, err
}

// vlanSummary é uma linha da lista de VLANs.
type vlanSummary struct {
	VLAN       uint16          `json:"vlan"`
	Name       string          `json:"name,omitempty"`
	Status     vlanpath.Status `json:"status"`
	Origins    []string        `json:"origins,omitempty"`
	Hops       int             `json:"hops"`
	Unreached  int             `json:"unreached"`
	ComputedAt time.Time       `json:"computed_at"`
}

// loadPaths lê todos os caminhos gravados pelo último ciclo completo.
func (h *Handler) loadPaths(c *gin.Context) ([]storedPath, error) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	rows, err := h.Store.ListVLANPaths(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]storedPath, 0, len(rows))
	for _, r := range rows {
		p, err := decodePath(r.Hops, r.Detail, r.ComputedAt.Time)
		if err != nil {
			// Uma linha ilegível não derruba a lista: fica de fora e no log.
			h.Log.ErrorContext(c.Request.Context(), "portal: caminho de VLAN ilegível", "vlan", r.VlanID, "erro", err.Error())
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func summarize(p storedPath) vlanSummary {
	s := vlanSummary{VLAN: p.VLAN, Name: p.Name, Status: p.Status, Hops: len(p.Hops), Unreached: len(p.Unreached), ComputedAt: p.ComputedAt}
	for _, o := range p.Origins {
		if !slices.Contains(s.Origins, o.Device) {
			s.Origins = append(s.Origins, o.Device)
		}
	}
	return s
}

// filterPaths aplica o filtro de status e a busca por VID ou nome.
func filterPaths(paths []storedPath, status, q string) []vlanSummary {
	q = strings.ToLower(strings.TrimSpace(q))
	out := []vlanSummary{}
	for _, p := range paths {
		if status != "" && string(p.Status) != status {
			continue
		}
		if q != "" && strconv.Itoa(int(p.VLAN)) != q && !strings.Contains(strings.ToLower(p.Name), q) {
			continue
		}
		out = append(out, summarize(p))
	}
	return out
}

func (h *Handler) vlans(c *gin.Context) {
	paths, err := h.loadPaths(c)
	if err != nil {
		h.fail(c, "os caminhos de VLAN", err)
		return
	}
	counts := map[string]int{}
	var at time.Time
	for _, p := range paths {
		counts[string(p.Status)]++
		at = p.ComputedAt
	}
	status, q := c.Query("status"), c.Query("q")
	h.render(c, "vlans", map[string]any{"VLANs": filterPaths(paths, status, q), "Total": len(paths), "Counts": counts,
		"Statuses": statusLabels, "Status": status, "Q": q, "ComputedAt": at})
}

func (h *Handler) apiVLANs(c *gin.Context) {
	paths, err := h.loadPaths(c)
	if err != nil {
		h.Log.ErrorContext(c.Request.Context(), "portal: os caminhos de VLAN", "erro", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"message": "erro ao ler os caminhos de VLAN; veja o log do serviço"})
		return
	}
	c.JSON(http.StatusOK, filterPaths(paths, c.Query("status"), c.Query("q")))
}

// vlanFinding é um finding de VLAN como a página e a API mostram.
type vlanFinding struct {
	Kind      string    `json:"kind"`
	Severity  string    `json:"severity"`
	ObjectKey string    `json:"object_key"`
	Text      string    `json:"texto"`
	LastSeen  time.Time `json:"last_seen"`
}

// errNoVLAN: a VLAN não tem caminho gravado (VID inválido, grupo
// desconhecido ou VLAN que não existe).
var errNoVLAN = errors.New("VLAN sem caminho gravado")

// loadVLAN lê o caminho e os findings abertos de uma VLAN.
func (h *Handler) loadVLAN(c *gin.Context, group, id string) (storedPath, []vlanFinding, error) {
	vid, err := strconv.Atoi(id)
	if group != vlanGroup || err != nil || vid < 1 || vid > 4094 {
		return storedPath{}, nil, errNoVLAN
	}
	ctx, cancel := queryCtx(c)
	defer cancel()
	row, err := h.Store.GetVLANPath(ctx, int32(vid)) // #nosec G109 G115 -- 1..4094 conferido acima
	if errors.Is(err, pgx.ErrNoRows) {
		return storedPath{}, nil, errNoVLAN
	}
	if err != nil {
		return storedPath{}, nil, err
	}
	p, err := decodePath(row.Hops, row.Detail, row.ComputedAt.Time)
	if err != nil {
		return storedPath{}, nil, err
	}
	rows, err := h.Store.FindingsByVLAN(ctx, strconv.Itoa(vid))
	if err != nil {
		return storedPath{}, nil, err
	}
	return p, vlanFindings(rows), nil
}

func vlanFindings(rows []store.Finding) []vlanFinding {
	out := make([]vlanFinding, 0, len(rows))
	for _, r := range rows {
		var d vlanpath.FindingDetail
		_ = json.Unmarshal(r.Detail, &d) // detail inválido: fica sem texto
		out = append(out, vlanFinding{Kind: r.Kind, Severity: r.Severity, ObjectKey: r.ObjectKey, Text: d.Texto, LastSeen: r.LastSeen.Time.UTC()})
	}
	return out
}

func (h *Handler) vlan(c *gin.Context) {
	p, findings, err := h.loadVLAN(c, vlanGroup, c.Param("id"))
	if errors.Is(err, errNoVLAN) {
		c.String(http.StatusNotFound, "VLAN %q sem caminho gravado no último ciclo completo", c.Param("id"))
		return
	}
	if err != nil {
		h.fail(c, "o caminho da VLAN", err)
		return
	}
	h.render(c, "vlan", map[string]any{"Path": p, "Findings": findings})
}

// vlanPathResponse é a resposta de GET /api/v1/vlans/{group}/{id}/path.
type vlanPathResponse struct {
	storedPath
	Findings []vlanFinding `json:"findings"`
}

func (h *Handler) apiVLANPath(c *gin.Context) {
	p, findings, err := h.loadVLAN(c, c.Param("group"), c.Param("id"))
	switch {
	case errors.Is(err, errNoVLAN):
		c.JSON(http.StatusNotFound, gin.H{"message": "VLAN sem caminho gravado no último ciclo completo"})
	case err != nil:
		h.Log.ErrorContext(c.Request.Context(), "portal: o caminho da VLAN", "erro", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"message": "erro ao ler o caminho da VLAN; veja o log do serviço"})
	default:
		c.JSON(http.StatusOK, vlanPathResponse{storedPath: p, Findings: findings})
	}
}

// deviceVLAN é uma VLAN de que o device participa, para a página dele.
type deviceVLAN struct {
	VLAN   uint16
	Name   string
	Status vlanpath.Status
	Role   string // origem, no caminho, não verificado, não alcançado
}

// deviceVLANs são as VLANs em que o device aparece (origem, passo ou não
// alcançado). key é a chave do id_map: o nome comparado como entre as
// fontes (normalize.DeviceKey), sem o sufixo #<netbox_id>.
func deviceVLANs(paths []storedPath, key string) []deviceVLAN {
	base, _, _ := strings.Cut(key, "#")
	want := normalize.DeviceKey(base)
	same := func(d string) bool { return normalize.DeviceKey(d) == want }
	var out []deviceVLAN
	for _, p := range paths {
		role := ""
		for _, o := range p.Origins {
			if same(o.Device) {
				role = "origem"
			}
		}
		for _, hp := range p.Hops {
			if role == "" && same(hp.Device) {
				role = "no caminho"
				if hp.Unverified {
					role = "não verificado"
				}
			}
		}
		for _, d := range p.Unreached {
			if role == "" && same(d) {
				role = "não alcançado"
			}
		}
		if role != "" {
			out = append(out, deviceVLAN{VLAN: p.VLAN, Name: p.Name, Status: p.Status, Role: role})
		}
	}
	return out
}
