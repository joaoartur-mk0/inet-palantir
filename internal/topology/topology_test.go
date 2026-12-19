package topology

import (
	"encoding/json"
	"net/netip"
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
	s := Build(view, nb, names, nil, time.Unix(0, 0))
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
}

func TestMapaDeOutroPOPSoComOQueEncostaNele(t *testing.T) {
	view, nb, names := cenario()
	m := BuildMap(Build(view, nb, names, nil, time.Unix(0, 0)), "pop-norte")
	require.Len(t, m.Edges, 1)
	assert.Equal(t, StatePortDown, m.Edges[0].State)
	assert.Len(t, m.Nodes, 2)
}

func TestSnapshotIdaEVoltaEmJSON(t *testing.T) {
	view, nb, names := cenario()
	s := Build(view, nb, names, nil, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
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
	BuildMap(Build(view, nb, names, nil, time.Now()), "pop-centro")
	after, _ := json.Marshal(nb)
	afterView, _ := json.Marshal(view)
	assert.JSONEq(t, string(before), string(after), "não muda o NetBox lido")
	assert.JSONEq(t, string(beforeView), string(afterView))
}

func TestR10_SnapshotSemSegredo(t *testing.T) {
	view, nb, names := cenario()
	nb.Devices[0].CredentialProfile = "padrao-rb"
	raw, err := json.Marshal(Build(view, nb, names, nil, time.Now()))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "padrao-rb", "nem o nome do perfil de credencial")
}

func TestCaboEDeviceCriadosNoCicloEntramNaFoto(t *testing.T) {
	view, nb, names := cenario()
	nb.Catalog.Sites = []model.CatalogItem{{Slug: "pop-centro", Name: "pop-centro"}}
	names["sw-novo-01"] = "SW-NOVO-01"
	view.Links = append(view.Links, model.Link{A: ref("sw-novo-01", "ge1"), B: ref("sw-centro-02", "GigabitEthernet0/0/9"), BothSides: true})
	applied := []model.Change{
		{Kind: model.KindDevice, Op: model.OpCreate, Key: "SW-NOVO-01", Field: model.FieldSite, To: "pop-centro"},
		{Kind: model.KindDevice, Op: model.OpCreate, Key: "SW-NOVO-01", Field: model.FieldRole, To: "sw"},
		// O cabo do enlace sem cabo foi criado neste ciclo.
		{Kind: model.KindCable, Op: model.OpCreate, Key: "SW-CENTRO-01|GigabitEthernet0/0/9~SW-CENTRO-02|GigabitEthernet0/0/9", Field: "a", To: "x"},
		{Kind: model.KindCable, Op: model.OpCreate, Key: "chave-invalida"},
	}
	m := BuildMap(Build(view, nb, names, applied, time.Now()), "pop-centro")
	st := estados(m)
	assert.Equal(t, StateOK, st["GigabitEthernet0/0/9~GigabitEthernet0/0/9"], "cabo criado agora já conta")
	assert.Equal(t, StateNoCable, st["GigabitEthernet0/0/9~ge1"], "device criado agora já aparece")
	var novo Node
	for _, n := range m.Nodes {
		if n.ID == "SW-NOVO-01" {
			novo = n
		}
	}
	assert.Equal(t, Node{ID: "SW-NOVO-01", Site: "pop-centro", Role: "sw"}, novo)
}

func TestMapaSemSites(t *testing.T) {
	m := BuildMap(Snapshot{Devices: []Device{{Name: "X"}}}, "")
	assert.Empty(t, m.Sites)
	assert.NotNil(t, m.Sites, "lista vazia no JSON, não null")
}

func TestMapaMostraSemFioERetirados(t *testing.T) {
	view, nb, names := cenario()
	nb.Links = append(nb.Links,
		model.Link{A: ref("RB-CENTRO-01", "wlan1"), B: ref("SW-CENTRO-02", "wlan1"), Wireless: true, NetBoxID: 7, Status: model.LinkConnected},
		model.Link{A: ref("SW-CENTRO-01", "ge9"), B: ref("SW-CENTRO-02", "ge9"), NetBoxID: 20, Status: model.LinkDecommissioning})
	applied := []model.Change{
		{Kind: model.KindCable, Op: model.OpUpdate, Key: "SW-CENTRO-01|GigabitEthernet0/0/2~SW-CENTRO-02|GigabitEthernet0/0/2", Field: model.FieldStatus, To: model.LinkDecommissioning},
		{Kind: model.KindWirelessLink, Op: model.OpCreate, Key: "RB-CENTRO-01|wlan2~SW-CENTRO-01|wlan2", Field: model.FieldA},
	}
	m := BuildMap(Build(view, nb, names, applied, time.Now()), "pop-centro")
	byIf := map[string]Edge{}
	for _, e := range m.Edges {
		byIf[e.AIf+"~"+e.BIf] = e
	}
	assert.True(t, byIf["wlan1~wlan1"].Wireless)
	assert.Equal(t, StateRetired, byIf["ge9~ge9"].State)
	assert.Equal(t, StateRetired, byIf["GigabitEthernet0/0/2~GigabitEthernet0/0/2"].State, "retirada neste ciclo")
	assert.True(t, byIf["wlan2~wlan2"].Wireless, "wireless link criado neste ciclo")
}

func vid(v uint16) *uint16 { return &v }

// edgeByIfs acha a aresta pelas portas (em qualquer ordem).
func edgeByIfs(t *testing.T, m Map, a, b string) Edge {
	t.Helper()
	for _, e := range m.Edges {
		if (e.AIf == a && e.BIf == b) || (e.AIf == b && e.BIf == a) {
			return e
		}
	}
	require.Failf(t, "aresta ausente", "%s~%s", a, b)
	return Edge{}
}

func TestFotoGuardaAsVLANsDasPortasEOMapaMostraAsDoEnlace(t *testing.T) {
	view, nb, names := cenario()
	view.Interfaces[0] = model.Interface{Device: "rb-centro-01", Name: "ether1", OperUp: up(true), Mode: model.ModeTagged, TaggedVLANs: []uint16{10, 20, 30}}
	view.Interfaces = append(view.Interfaces,
		model.Interface{Device: "sw-centro-01", Name: "GigabitEthernet0/0/1", Mode: model.ModeTagged, NativeVLAN: vid(1), TaggedVLANs: []uint16{20, 10}},
		// Só a PVID: não diz as VLANs.
		model.Interface{Device: "sw-centro-02", Name: "GigabitEthernet0/0/9", NativeVLAN: vid(1)},
		model.Interface{Device: "sw-centro-01", Name: "GigabitEthernet0/0/9", Mode: model.ModeTaggedAll},
	)
	s := Build(view, nb, names, nil, time.Now())
	p := s.Ports[model.InterfaceKey("SW-CENTRO-01", "GigabitEthernet0/0/1")]
	assert.Equal(t, model.ModeTagged, p.Mode)
	assert.Equal(t, []uint16{20, 10}, p.Tagged)

	m := BuildMap(s, "pop-centro")
	e := edgeByIfs(t, m, "ether1", "GigabitEthernet0/0/1")
	assert.Equal(t, []uint16{10, 20}, e.VLANs, "as comuns às duas pontas")
	assert.Empty(t, e.VLANsOneSide, "30 e 1: um lado diz que não passam")
	assert.True(t, e.VLANsComplete)
	e = edgeByIfs(t, m, "GigabitEthernet0/0/9", "GigabitEthernet0/0/9")
	assert.Equal(t, []uint16{1}, e.VLANs, "a PVID passa pelas duas pontas")
	assert.True(t, e.AllVLANsOneSide, "tagged-all de um lado, o outro só com a PVID")
	assert.False(t, e.VLANsComplete)
}

func TestVLANsDoEnlace(t *testing.T) {
	trunk := Port{Mode: model.ModeTagged, Native: vid(1), Tagged: []uint16{10, 20}}
	all := Port{Mode: model.ModeTaggedAll}
	access := Port{Mode: model.ModeAccess, Native: vid(20)}
	noPVID := Port{Mode: model.ModeAccess}
	pvid := Port{Native: vid(1)}
	vlans := func(a, b Port, okA, okB bool) Edge {
		var e Edge
		edgeVLANs(&e, a, b, okA, okB)
		return e
	}

	assert.Equal(t, Edge{VLANs: []uint16{20}, VLANsComplete: true}, vlans(trunk, access, true, true))
	assert.Equal(t, Edge{VLANs: []uint16{1, 10, 20}, VLANsComplete: true}, vlans(all, trunk, true, true))
	assert.Equal(t, Edge{AllVLANs: true, VLANsComplete: true}, vlans(all, all, true, true))
	assert.Equal(t, Edge{VLANsComplete: true}, vlans(trunk, noPVID, true, true),
		"as duas pontas informam e não há VLAN em comum: fora, não sem dado")
	assert.Equal(t, Edge{VLANs: []uint16{1}, VLANsOneSide: []uint16{10, 20}, VLANsComplete: true}, vlans(pvid, trunk, true, true),
		"só a PVID: a nativa passa pelas duas, o resto só por uma (como o vlanpath)")
	assert.Equal(t, Edge{VLANsOneSide: []uint16{1, 10, 20}, VLANsComplete: true}, vlans(trunk, Port{}, true, false))
	assert.Equal(t, Edge{AllVLANsOneSide: true}, vlans(all, Port{}, true, false))
	assert.Equal(t, Edge{}, vlans(Port{}, Port{}, false, false))
}

func TestMapaDeTodosOsPOPs(t *testing.T) {
	view, nb, names := cenario()
	m := BuildMap(Build(view, nb, names, nil, time.Now()), AllSites)
	assert.Len(t, m.Nodes, 4)
	for _, n := range m.Nodes {
		assert.False(t, n.Foreign, n.ID)
	}
	assert.Equal(t, []string{"pop-centro", "pop-norte"}, m.Sites)
}

func TestFotoAntigaSemVLANsAbreNoMapa(t *testing.T) {
	old := `{"taken_at":"2026-12-01T10:00:00Z","devices":[{"name":"A","site":"s"},{"name":"B","site":"s"}],
		"links":[{"a":{"device":"A","interface":"1"},"b":{"device":"B","interface":"2"},"cable":true,"observed":true,"both_sides":true}],
		"ports":{"A|1":{"oper_up":true}}}`
	var s Snapshot
	require.NoError(t, json.Unmarshal([]byte(old), &s))
	m := BuildMap(s, "s")
	require.Len(t, m.Edges, 1)
	assert.Equal(t, StateOK, m.Edges[0].State)
	assert.Empty(t, m.Edges[0].VLANs)
}

func TestFotoGuardaDetalhesDoDevice(t *testing.T) {
	view, nb, names := cenario()
	nb.Devices[0].MgmtIP = netip.MustParseAddr("10.0.0.1")
	nb.Devices[0].Vendor = "MikroTik"
	nb.Devices[0].Model = "CCR2004"
	view.Devices = []model.Device{
		{Name: "rb-centro-01", MAC: "02:00:00:00:00:01", Vendor: "Outro", MgmtIP: netip.MustParseAddr("10.9.9.9")},
		{Name: "sw-centro-01", Vendor: "Huawei", Model: "S5720", MgmtIP: netip.MustParseAddr("10.0.0.2")},
		{Name: "desconhecido", MAC: "02:00:00:00:00:99"},
	}
	view.Interfaces = append(view.Interfaces,
		model.Interface{Device: "rb-centro-01", Name: "ether10", NativeVLAN: vid(30)},
		model.Interface{Device: "rb-centro-01", Name: "ether2", Mode: model.ModeTagged, TaggedVLANs: []uint16{20, 10}},
		model.Interface{Device: "sw-centro-01", Name: "GigabitEthernet0/0/1"},
		model.Interface{Device: "desconhecido", Name: "eth0"},
	)
	view.VLANs = []model.VLAN{{Device: "sw-centro-01", ID: 100, Name: "gerencia"}, {Device: "sw-centro-01", ID: 5}}

	s := Build(view, nb, names, nil, time.Now())
	by := map[string]Device{}
	for _, d := range s.Devices {
		by[d.Name] = d
	}

	rb := by["RB-CENTRO-01"]
	// NetBox vence IP, fabricante e modelo; MAC só vem da observação.
	assert.Equal(t, "10.0.0.1", rb.IP)
	assert.Equal(t, "MikroTik", rb.Vendor)
	assert.Equal(t, "CCR2004", rb.Model)
	assert.Equal(t, "02:00:00:00:00:01", rb.MAC)
	var ifs []string
	for _, i := range rb.Interfaces {
		ifs = append(ifs, i.Name)
	}
	assert.Equal(t, []string{"ether1", "ether2", "ether10", "sfp1"}, ifs, "ordem natural")
	// Sem tabela de VLANs: união das portas.
	assert.Equal(t, []VLANRef{{ID: 10}, {ID: 20}, {ID: 30}}, rb.VLANs)

	sw := by["SW-CENTRO-01"]
	assert.Equal(t, "10.0.0.2", sw.IP, "sem IP no NetBox, usa o observado")
	assert.Equal(t, "Huawei", sw.Vendor)
	assert.Equal(t, "S5720", sw.Model)
	assert.Equal(t, []VLANRef{{ID: 5}, {ID: 100, Name: "gerencia"}}, sw.VLANs)
	assert.Len(t, sw.Interfaces, 1)

	assert.Empty(t, by["RB-NORTE-01"].Interfaces)
	assert.Empty(t, by["RB-NORTE-01"].VLANs)

	m := BuildMap(s, "pop-centro")
	ips := map[string]string{}
	for _, n := range m.Nodes {
		ips[n.ID] = n.IP
	}
	assert.Equal(t, "10.0.0.1", ips["RB-CENTRO-01"])
	assert.Empty(t, ips["SW-CENTRO-02"])
}

func TestOrdemNaturalDasInterfaces(t *testing.T) {
	assert.Negative(t, naturalCmp("ether2", "ether10"))
	assert.Negative(t, naturalCmp("GigabitEthernet0/0/9", "GigabitEthernet0/0/10"))
	assert.Negative(t, naturalCmp("ether9", "sfp1"))
	assert.Zero(t, naturalCmp("gpon-olt_1/1/1", "gpon-olt_1/1/1"))
	assert.Positive(t, naturalCmp("ether10", "ether02"))
}

func TestDeviceDaFoto(t *testing.T) {
	view, nb, names := cenario()
	// Dois nomes da visão para o mesmo device: a porta entra uma vez.
	names["rb-centro-01.inet"] = "RB-CENTRO-01"
	view.Interfaces = append(view.Interfaces, model.Interface{Device: "rb-centro-01.inet", Name: "ether1"},
		model.Interface{Device: "sw-centro-01", Name: "ge1", Mode: model.ModeTaggedAll})
	raw, err := json.Marshal(Build(view, nb, names, nil, time.Now()))
	require.NoError(t, err)
	snap, err := ParseSnapshot(raw)
	require.NoError(t, err)

	d, ok := snap.Device("RB-CENTRO-01")
	require.True(t, ok)
	assert.Equal(t, "rb", d.Role)
	assert.Len(t, d.Interfaces, 2)
	assert.False(t, d.AllVLANs)
	sw, _ := snap.Device("SW-CENTRO-01")
	assert.True(t, sw.AllVLANs, "porta tagged-all sem tabela de VLANs")

	_, ok = snap.Device("NAO-EXISTE")
	assert.False(t, ok)

	_, err = ParseSnapshot([]byte("{"))
	assert.Error(t, err)
}

func TestFotoAntigaSemDetalhes(t *testing.T) {
	// Foto gravada antes dos campos novos: tudo vazio, sem erro.
	raw := []byte(`{"sites":["pop-centro"],"devices":[{"name":"RB-CENTRO-01","site":"pop-centro","role":"rb"}]}`)
	snap, err := ParseSnapshot(raw)
	require.NoError(t, err)
	d, ok := snap.Device("RB-CENTRO-01")
	require.True(t, ok)
	assert.Empty(t, d.IP)
	assert.Empty(t, d.Interfaces)
	m, err := MapFromSnapshot(raw, "")
	require.NoError(t, err)
	require.Len(t, m.Nodes, 1)
	assert.Empty(t, m.Nodes[0].IP)
}

// Cabo do NetBox confirmado por um lado só (o outro device não anuncia
// LLDP, como as OLTs): o enlace está ok, não em dúvida.
func TestCaboVistoPorUmLadoEstaOK(t *testing.T) {
	view, nb, names := cenario()
	view.Links[0].BothSides = false
	m := BuildMap(Build(view, nb, names, nil, time.Unix(0, 0)), "pop-centro")
	assert.Equal(t, StateOK, estados(m)["ether1~GigabitEthernet0/0/1"])
}

// Enlace de interface lógica (VLAN, VPLS) não é ligação física e fica fora
// do mapa.
func TestEnlaceDeInterfaceVirtualForaDoMapa(t *testing.T) {
	view, nb, names := cenario()
	view.Interfaces = append(view.Interfaces, model.Interface{Device: "rb-centro-01", Name: "vpls-300", Type: "propVirtual"})
	view.Links = append(view.Links,
		model.Link{A: ref("rb-centro-01", "vpls-300"), B: ref("sw-centro-01", "if-1")},
		model.Link{A: ref("rb-centro-01", "vlan-300"), B: ref("sw-centro-02", "if-1")})
	s := Build(view, nb, names, nil, time.Unix(0, 0))
	for _, l := range s.Links {
		assert.NotEqual(t, "if-1", l.B.Interface, "%v", l)
		assert.NotEqual(t, "if-1", l.A.Interface, "%v", l)
	}
}
