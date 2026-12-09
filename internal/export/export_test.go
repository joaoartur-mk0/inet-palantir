package export

import (
	"encoding/xml"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o750))
		require.NoError(t, os.WriteFile(path, got, 0o600))
	}
	want, err := os.ReadFile(path) // #nosec G304 -- arquivo-ouro do próprio teste
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func mapa() topology.Map {
	return topology.Map{Site: "pop-centro",
		Nodes: []topology.Node{
			{ID: "SW-CENTRO-01", Role: "sw"}, {ID: "RB-CENTRO-01", Role: "rb"}, {ID: "RB-NORTE-01", Role: "rb", Foreign: true},
		},
		Edges: []topology.Edge{
			{Source: "RB-CENTRO-01", Target: "SW-CENTRO-01", AIf: "ether1", BIf: "ge1", State: topology.StateOK, VLANs: []uint16{10, 20}, VLANsOneSide: []uint16{30}},
			{Source: "RB-CENTRO-01", Target: "RB-NORTE-01", AIf: "sfp1", BIf: "sfp1", State: topology.StateNoLink},
		}}
}

func caminho() vlanpath.Path {
	return vlanpath.Path{VLAN: 10, Name: "clientes", Status: vlanpath.StatusPartial,
		Origins: []model.VLANOrigin{{VLAN: 10, Device: "RB-CENTRO-01", Interface: "vlan10", Kind: model.OriginGateway}},
		Hops: []vlanpath.Hop{
			{Device: "SW-CENTRO-01", InIf: "ge1", From: "RB-CENTRO-01", OutIf: "ether1", Tagged: true},
			{Device: "OLT-01", InIf: "gei_1/3/1", From: "SW-CENTRO-01", OutIf: "ge2", Tagged: true, Unverified: true},
		},
		Unreached: []string{"SW-CENTRO-09"}}
}

func TestExportacaoDoMapa(t *testing.T) {
	g := FromMap(mapa())
	golden(t, "mapa.dot", DOT(g))
	d, err := DrawIO(g)
	require.NoError(t, err)
	golden(t, "mapa.drawio", d)
}

func TestExportacaoDoCaminhoDeVLAN(t *testing.T) {
	g := FromPath(caminho())
	golden(t, "vlan.dot", DOT(g))
	d, err := DrawIO(g)
	require.NoError(t, err)
	golden(t, "vlan.drawio", d)
	// Colunas: origem, um passo, dois passos; não alcançado depois.
	layers := map[string]int{}
	for _, n := range g.Nodes {
		layers[n.ID] = n.Layer
	}
	assert.Equal(t, map[string]int{"RB-CENTRO-01": 0, "SW-CENTRO-01": 1, "OLT-01": 2, "SW-CENTRO-09": 3}, layers)
}

func TestExportacaoDeterministica(t *testing.T) {
	m := mapa()
	a := DOT(FromMap(m))
	m.Nodes[0], m.Nodes[2] = m.Nodes[2], m.Nodes[0]
	m.Edges[0], m.Edges[1] = m.Edges[1], m.Edges[0]
	assert.Equal(t, string(a), string(DOT(FromMap(m))))
}

func TestNomeDoEquipamentoNaoQuebraOsArquivos(t *testing.T) {
	evil := `SW"];x[label="pwn` + "\n" + `<b>&`
	m := topology.Map{Site: "s", Nodes: []topology.Node{{ID: evil}, {ID: "B"}},
		Edges: []topology.Edge{{Source: evil, Target: "B", AIf: `a"b`, BIf: `c\d`, State: topology.StateOK}}}
	dot := string(DOT(FromMap(m)))
	assert.Contains(t, dot, `"SW\"];x[label=\"pwn\n<b>&"`, "aspas escapadas, quebra de linha como \\n")
	assert.NotContains(t, dot, "\n<b>", "nenhuma linha nova vinda do nome")
	assert.Contains(t, dot, `a\"b — c\\d`)

	d, err := DrawIO(FromMap(m))
	require.NoError(t, err)
	var f mxFile
	require.NoError(t, xml.Unmarshal(d, &f), "XML bem-formado")
	found := false
	for _, c := range f.Diagram.Model.Cells {
		if c.Value != nil && strings.HasPrefix(*c.Value, `SW"]`) {
			found = true
			assert.Equal(t, evil, *c.Value, "valor preservado como texto")
			assert.Contains(t, c.Style, "html=0")
		}
	}
	assert.True(t, found)
}

func TestDrawIOIgnoraArestaSemNo(t *testing.T) {
	g := Graph{Title: "x", Nodes: []Node{{ID: "A", Label: "A"}}, Edges: []Edge{{From: "A", To: "Z"}}}
	d, err := DrawIO(g)
	require.NoError(t, err)
	assert.NotContains(t, string(d), `edge="1"`)
}

func TestCaminhoComPassosMistosFicaComOEstiloMaisFirme(t *testing.T) {
	p := vlanpath.Path{VLAN: 30, Status: vlanpath.StatusMultiOrigin,
		Origins: []model.VLANOrigin{{VLAN: 30, Device: "RB-A"}, {VLAN: 30, Device: "RB-B"}},
		Hops: []vlanpath.Hop{
			{Device: "SW-1", From: "RB-A", Unverified: true},
			{Device: "SW-1", From: "RB-B"},
			{Device: "RB-B", From: "SW-1"},
		}}
	g := FromPath(p)
	style := map[string]Node{}
	for _, n := range g.Nodes {
		style[n.ID] = n
	}
	assert.Equal(t, StyleNode, style["SW-1"].Style, "chegou também por um passo conferido")
	assert.Equal(t, StyleOrigin, style["RB-B"].Style)
	assert.Equal(t, 0, style["RB-B"].Layer)
}
