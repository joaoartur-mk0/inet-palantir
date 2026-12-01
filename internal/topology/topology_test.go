package topology

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func up(v bool) *bool { return &v }

func ref(d, i string) model.IfRef { return model.IfRef{Device: d, Interface: i} }

// cenario: POP-CENTRO com RB e SW; um cabo para o POP-NORTE.
func cenario() (*model.View, *model.Intended, map[string]string) {
	nb := &model.Intended{
		Devices: []model.Device{
			{Name: "RB-CENTRO-01", Site: "pop-centro", Role: "rb", Platform: "routeros-v7", IDs: model.ExternalIDs{NetBox: 1}},
			{Name: "SW-CENTRO-01", Site: "pop-centro", Role: "sw", IDs: model.ExternalIDs{NetBox: 2}},
			{Name: "SW-CENTRO-02", Site: "pop-centro", Role: "sw", IDs: model.ExternalIDs{NetBox: 3}},
			{Name: "RB-NORTE-01", Site: "pop-norte", Role: "rb", IDs: model.ExternalIDs{NetBox: 4}},
		},
		Links: []model.Link{
			// ok: cabo e enlace visto pelos dois lados.
			{A: ref("RB-CENTRO-01", "ether1"), B: ref("SW-CENTRO-01", "GigabitEthernet0/0/1"), NetBoxID: 10, Source: model.LinkLLDP},
			// sem enlace observado.
			{A: ref("SW-CENTRO-01", "GigabitEthernet0/0/2"), B: ref("SW-CENTRO-02", "GigabitEthernet0/0/2"), NetBoxID: 11},
			// porta down, para outro POP.
			{A: ref("RB-CENTRO-01", "sfp1"), B: ref("RB-NORTE-01", "sfp1"), NetBoxID: 12},
		},
	}
	view := &model.View{
		Interfaces: []model.Interface{
			{Device: "rb-centro-01", Name: "ether1", OperUp: up(true)},
			{Device: "rb-centro-01", Name: "sfp1", OperUp: up(false)},
		},
		Links: []model.Link{
			{A: ref("sw-centro-01", "GigabitEthernet0/0/1"), B: ref("rb-centro-01", "ether1"), BothSides: true, Source: model.LinkLLDP},
			// enlace sem cabo.
			{A: ref("sw-centro-01", "GigabitEthernet0/0/9"), B: ref("sw-centro-02", "GigabitEthernet0/0/9"), BothSides: true, Source: model.LinkLLDP},
			// visto por um lado só.
			{A: ref("sw-centro-02", "GigabitEthernet0/0/3"), B: ref("rb-centro-01", "ether3"), Source: model.LinkLLDP},
			// device fora do NetBox: não entra.
			{A: ref("desconhecido", "eth0"), B: ref("rb-centro-01", "ether5"), BothSides: true},
		},
		Unavailable: []model.SourceError{{Source: "librenms"}},
	}
	names := map[string]string{"rb-centro-01": "RB-CENTRO-01", "sw-centro-01": "SW-CENTRO-01", "sw-centro-02": "SW-CENTRO-02"}
	return view, nb, names
}

func estados(m Map) map[string]string {
	out := map[string]string{}
	for _, e := range m.Edges {
		out[e.AIf+"~"+e.BIf] = e.State
	}
	return out
}

func TestMapaDoPOPComOsEstados(t *testing.T) {
	view, nb, names := cenario()
	s := Build(view, nb, names, time.Unix(0, 0))
	m := BuildMap(s, "pop-centro")

	assert.Equal(t, map[string]string{
		"ether1~GigabitEthernet0/0/1":               StateOK,
		"GigabitEthernet0/0/2~GigabitEthernet0/0/2": StateNoLink,
		"sfp1~sfp1": StatePortDown,
		"GigabitEthernet0/0/9~GigabitEthernet0/0/9": StateNoCable,
		"ether3~GigabitEthernet0/0/3":               StateDoubt,
	}, estados(m))
	var ids []string
	foreign := map[string]bool{}
	for _, n := range m.Nodes {
		ids = append(ids, n.ID)
		foreign[n.ID] = n.Foreign
	}
	assert.ElementsMatch(t, []string{"RB-CENTRO-01", "SW-CENTRO-01", "SW-CENTRO-02", "RB-NORTE-01"}, ids)
	assert.True(t, foreign["RB-NORTE-01"], "vizinho de outro POP")
	assert.False(t, foreign["RB-CENTRO-01"])
	assert.Equal(t, []string{"pop-centro", "pop-norte"}, m.Sites)
	assert.Equal(t, []string{"librenms"}, m.Unavailable, "o mapa avisa a fonte que faltou")
}

func TestMapaDeOutroPOPSoComOQueEncostaNele(t *testing.T) {
	view, nb, names := cenario()
	m := BuildMap(Build(view, nb, names, time.Unix(0, 0)), "pop-norte")
	require.Len(t, m.Edges, 1)
	assert.Equal(t, StatePortDown, m.Edges[0].State)
	assert.Len(t, m.Nodes, 2)
}

func TestSnapshotIdaEVoltaEmJSON(t *testing.T) {
	view, nb, names := cenario()
	s := Build(view, nb, names, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	var back Snapshot
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, BuildMap(s, "pop-centro"), BuildMap(back, "pop-centro"))
}

func TestR4_MapaSoLe(t *testing.T) {
	view, nb, names := cenario()
	before, _ := json.Marshal(nb)
	beforeView, _ := json.Marshal(view)
	BuildMap(Build(view, nb, names, time.Now()), "pop-centro")
	after, _ := json.Marshal(nb)
	afterView, _ := json.Marshal(view)
	assert.JSONEq(t, string(before), string(after), "não muda o NetBox lido")
	assert.JSONEq(t, string(beforeView), string(afterView))
}

func TestR10_SnapshotSemSegredo(t *testing.T) {
	view, nb, names := cenario()
	nb.Devices[0].CredentialProfile = "padrao-rb"
	raw, err := json.Marshal(Build(view, nb, names, time.Now()))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "padrao-rb", "nem o nome do perfil de credencial")
}
