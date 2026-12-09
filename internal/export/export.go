// Package export gera os mapas do Palantir em formatos de documentação
// (M6.3): Graphviz (DOT) e draw.io (.drawio, XML mxGraph sem compressão). Só
// monta texto a partir do mapa e dos caminhos já calculados; não executa
// nada externo.
package export

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// Estilos dos nós e das arestas (cores iguais às do portal).
const (
	StyleNode         = ""
	StyleOrigin       = "origem"
	StyleUnverified   = "nao-verificado"
	StyleUnreached    = "nao-alcancado"
	StyleForeign      = "outro-pop"
	StyleEdgeOK       = topology.StateOK
	StyleEdgeNoLink   = topology.StateNoLink
	StyleEdgePortDown = topology.StatePortDown
	StyleEdgeNoCable  = topology.StateNoCable
	StyleEdgeDoubt    = topology.StateDoubt
	StyleEdgeRetired  = topology.StateRetired
)

// Graph é o desenho a exportar.
type Graph struct {
	Title    string
	Directed bool
	Nodes    []Node
	Edges    []Edge
}

// Node é um device. Layer é a coluna no desenho (0 à esquerda).
type Node struct {
	ID    string
	Label string
	Style string
	Layer int
}

// Edge liga dois nós.
type Edge struct {
	From, To string
	Label    string
	Style    string
}

// colors: cor de cada estilo (preenchimento do nó ou traço da aresta) e se
// a linha é tracejada.
var colors = map[string]struct {
	Color  string
	Dashed bool
}{
	StyleNode:                 {"#446688", false},
	StyleOrigin:               {"#3366cc", false},
	StyleUnverified:           {"#dd7700", false},
	StyleUnreached:            {"#cc0000", false},
	StyleForeign:              {"#99aabb", false},
	StyleEdgeOK:               {"#22aa22", false},
	StyleEdgeNoLink:           {"#888888", true},
	StyleEdgePortDown:         {"#cc0000", false},
	StyleEdgeNoCable:          {"#dd7700", true},
	StyleEdgeDoubt:            {"#aa66cc", true},
	StyleEdgeRetired:          {"#999999", true},
	"vlan":                    {"#22aa22", false},
	"vlan-" + StyleUnverified: {"#dd7700", true},
}

func style(s string) (color string, dashed bool) {
	c, ok := colors[s]
	if !ok {
		return "#444444", false
	}
	return c.Color, c.Dashed
}

// roleLayer põe o roteador à esquerda, depois switches e OLTs.
func roleLayer(role string) int {
	switch strings.ToLower(role) {
	case "rb", "router", "roteador":
		return 0
	case "sw", "switch":
		return 1
	case "olt":
		return 2
	}
	return 3
}

// FromMap desenha o mapa físico de um POP (ou de todos).
func FromMap(m topology.Map) Graph {
	title := "Topologia " + m.Site
	if m.Site == topology.AllSites {
		title = "Topologia de todos os POPs"
	}
	g := Graph{Title: title}
	for _, n := range m.Nodes {
		label := n.ID
		if n.Role != "" {
			label += "\n" + n.Role
		}
		st := StyleNode
		layer := roleLayer(n.Role)
		if n.Foreign {
			st, layer = StyleForeign, 3
		}
		g.Nodes = append(g.Nodes, Node{ID: n.ID, Label: label, Style: st, Layer: layer})
	}
	for _, e := range m.Edges {
		label := e.AIf + " — " + e.BIf
		switch {
		case e.AllVLANs:
			label += "\nVLANs: todas"
		case len(e.VLANs) > 0:
			label += "\nVLANs: " + vlanList(e.VLANs)
		}
		switch {
		case e.AllVLANsOneSide:
			label += "\numa ponta: todas"
		case len(e.VLANsOneSide) > 0:
			label += "\numa ponta: " + vlanList(e.VLANsOneSide)
		}
		g.Edges = append(g.Edges, Edge{From: e.Source, To: e.Target, Label: label, Style: e.State})
	}
	return g
}

// vlanList resume as VLANs de um enlace (até 12, depois a contagem).
func vlanList(vs []uint16) string {
	parts := make([]string, 0, len(vs))
	for i, v := range vs {
		if i == 12 {
			parts = append(parts, fmt.Sprintf("+%d", len(vs)-12))
			break
		}
		parts = append(parts, fmt.Sprint(v))
	}
	return strings.Join(parts, ",")
}

// FromPath desenha o caminho de uma VLAN: origens à esquerda e cada passo
// uma coluna adiante; os não alcançados na última coluna.
func FromPath(p vlanpath.Path) Graph {
	title := fmt.Sprintf("VLAN %d", p.VLAN)
	if p.Name != "" {
		title += " " + p.Name
	}
	g := Graph{Title: title, Directed: true}
	layer := map[string]int{}
	nodes := map[string]*Node{}
	var order []string
	add := func(id, st string, l int) {
		if n, ok := nodes[id]; ok {
			// A origem vence; um passo conferido vence um não verificado
			// (o nó fica com o estilo mais firme dos passos que chegam).
			switch {
			case st == StyleOrigin:
				n.Style, n.Layer = StyleOrigin, 0
				layer[id] = 0
			case st == StyleNode && n.Style == StyleUnverified:
				n.Style = StyleNode
			}
			return
		}
		nodes[id] = &Node{ID: id, Label: id, Style: st, Layer: l}
		layer[id] = l
		order = append(order, id)
	}
	for _, o := range p.Origins {
		add(o.Device, StyleOrigin, 0)
	}
	last := 0
	for _, h := range p.Hops {
		add(h.From, StyleNode, 0)
		st := StyleNode
		if h.Unverified {
			st = StyleUnverified
		}
		l := layer[h.From] + 1
		add(h.Device, st, l)
		last = max(last, layer[h.Device])
		tag := "tagged"
		if !h.Tagged {
			tag = "sem tag"
		}
		es := "vlan"
		if h.Unverified {
			es = "vlan-" + StyleUnverified
		}
		g.Edges = append(g.Edges, Edge{From: h.From, To: h.Device, Label: h.OutIf + " → " + h.InIf + " (" + tag + ")", Style: es})
	}
	for _, d := range p.Unreached {
		add(d, StyleUnreached, last+1)
	}
	for _, id := range order {
		g.Nodes = append(g.Nodes, *nodes[id])
	}
	return g
}

// sorted devolve os nós por coluna e nome, para a saída não depender da
// ordem de entrada.
func (g Graph) sorted() []Node {
	ns := slices.Clone(g.Nodes)
	slices.SortStableFunc(ns, func(a, b Node) int { return cmp.Or(cmp.Compare(a.Layer, b.Layer), cmp.Compare(a.ID, b.ID)) })
	return ns
}

func (g Graph) sortedEdges() []Edge {
	es := slices.Clone(g.Edges)
	slices.SortStableFunc(es, func(a, b Edge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Label, b.Label))
	})
	return es
}
