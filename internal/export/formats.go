package export

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
)

// dotQuote escreve uma string DOT entre aspas: aspas e barras escapadas e a
// quebra de linha como \n (o nome vem dos equipamentos e não pode fechar a
// string nem injetar atributos).
func dotQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// DOT gera o grafo em Graphviz (dot). Ordem determinística.
func DOT(g Graph) []byte {
	var b bytes.Buffer
	kind, arrow := "graph", "--"
	if g.Directed {
		kind, arrow = "digraph", "->"
	}
	fmt.Fprintf(&b, "%s %s {\n", kind, dotQuote(g.Title))
	fmt.Fprintf(&b, "  graph [rankdir=LR, fontname=\"Helvetica\", labelloc=t, label=%s];\n", dotQuote(g.Title))
	b.WriteString("  node [shape=box, style=\"rounded,filled\", fontname=\"Helvetica\", fontsize=10, fontcolor=white];\n")
	b.WriteString("  edge [fontname=\"Helvetica\", fontsize=8];\n")
	for _, n := range g.sorted() {
		color, _ := style(n.Style)
		fmt.Fprintf(&b, "  %s [label=%s, fillcolor=%s];\n", dotQuote(n.ID), dotQuote(n.Label), dotQuote(color))
	}
	for _, e := range g.sortedEdges() {
		color, dashed := style(e.Style)
		extra := ""
		if dashed {
			extra = ", style=dashed"
		}
		fmt.Fprintf(&b, "  %s %s %s [label=%s, color=%s%s];\n", dotQuote(e.From), arrow, dotQuote(e.To), dotQuote(e.Label), dotQuote(color), extra)
	}
	b.WriteString("}\n")
	return b.Bytes()
}

// Estrutura do arquivo .drawio (mxfile sem compressão).
type mxFile struct {
	XMLName xml.Name  `xml:"mxfile"`
	Host    string    `xml:"host,attr"`
	Diagram mxDiagram `xml:"diagram"`
}

type mxDiagram struct {
	ID    string  `xml:"id,attr"`
	Name  string  `xml:"name,attr"`
	Model mxModel `xml:"mxGraphModel"`
}

type mxModel struct {
	Grid     int      `xml:"grid,attr"`
	GridSize int      `xml:"gridSize,attr"`
	Page     int      `xml:"page,attr"`
	Cells    []mxCell `xml:"root>mxCell"`
}

type mxCell struct {
	ID       string      `xml:"id,attr"`
	Value    *string     `xml:"value,attr"`
	Style    string      `xml:"style,attr,omitempty"`
	Vertex   string      `xml:"vertex,attr,omitempty"`
	Edge     string      `xml:"edge,attr,omitempty"`
	Parent   string      `xml:"parent,attr,omitempty"`
	Source   string      `xml:"source,attr,omitempty"`
	Target   string      `xml:"target,attr,omitempty"`
	Geometry *mxGeometry `xml:"mxGeometry"`
}

type mxGeometry struct {
	X        int    `xml:"x,attr,omitempty"`
	Y        int    `xml:"y,attr,omitempty"`
	Width    int    `xml:"width,attr,omitempty"`
	Height   int    `xml:"height,attr,omitempty"`
	Relative string `xml:"relative,attr,omitempty"`
	As       string `xml:"as,attr"`
}

// Tamanho e espaçamento dos nós no draw.io.
const (
	nodeW, nodeH = 150, 44
	colGap       = 260
	rowGap       = 80
)

// DrawIO gera o grafo como arquivo .drawio, com as posições de um desenho em
// colunas (Layer). Os rótulos vão com html=0: o draw.io os mostra como
// texto, nunca como HTML.
func DrawIO(g Graph) ([]byte, error) {
	cells := []mxCell{{ID: "0"}, {ID: "1", Parent: "0"}}
	ids := map[string]string{}
	rows := map[int]int{}
	for i, n := range g.sorted() {
		id := fmt.Sprintf("n%d", i+1)
		ids[n.ID] = id
		color, _ := style(n.Style)
		label := n.Label
		cells = append(cells, mxCell{
			ID: id, Value: &label, Vertex: "1", Parent: "1",
			Style:    "rounded=1;whiteSpace=wrap;html=0;fontColor=#ffffff;strokeColor=none;fillColor=" + color + ";",
			Geometry: &mxGeometry{X: n.Layer * colGap, Y: rows[n.Layer] * rowGap, Width: nodeW, Height: nodeH, As: "geometry"},
		})
		rows[n.Layer]++
	}
	for i, e := range g.sortedEdges() {
		src, okS := ids[e.From]
		dst, okD := ids[e.To]
		if !okS || !okD {
			continue // aresta para device fora do desenho
		}
		color, dashed := style(e.Style)
		st := "html=0;fontSize=9;strokeWidth=2;strokeColor=" + color + ";"
		if g.Directed {
			st += "endArrow=block;"
		} else {
			st += "endArrow=none;"
		}
		if dashed {
			st += "dashed=1;"
		}
		label := e.Label
		cells = append(cells, mxCell{
			ID: fmt.Sprintf("e%d", i+1), Value: &label, Edge: "1", Parent: "1", Source: src, Target: dst, Style: st,
			Geometry: &mxGeometry{Relative: "1", As: "geometry"},
		})
	}
	f := mxFile{Host: "palantir", Diagram: mxDiagram{ID: "palantir", Name: g.Title, Model: mxModel{Grid: 1, GridSize: 10, Page: 0, Cells: cells}}}
	out, err := xml.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("gerar draw.io: %w", err)
	}
	return append(append([]byte(xml.Header), out...), '\n'), nil
}

// Formatos aceitos por Render.
const (
	FormatDOT    = "dot"
	FormatDrawIO = "drawio"
)

// Render escreve g no formato pedido (dot ou drawio).
func Render(g Graph, format string) ([]byte, error) {
	switch format {
	case FormatDOT:
		return DOT(g), nil
	case FormatDrawIO:
		return DrawIO(g)
	}
	return nil, fmt.Errorf("formato %q desconhecido: use dot ou drawio", format)
}
