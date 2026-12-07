package vlanpath

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func vid(v uint16) *uint16 { return &v }

func trunk(dev, name string, vlans ...uint16) model.Interface {
	return model.Interface{Device: dev, Name: name, Mode: model.ModeTagged, TaggedVLANs: vlans}
}

func access(dev, name string, v uint16) model.Interface {
	return model.Interface{Device: dev, Name: name, Mode: model.ModeAccess, NativeVLAN: vid(v)}
}

func link(a, ai, b, bi string) model.Link {
	return model.Link{A: model.IfRef{Device: a, Interface: ai}, B: model.IfRef{Device: b, Interface: bi}, BothSides: true}
}

func gw(dev, ifname, cidr string) model.IPAddr {
	return model.IPAddr{Device: dev, Interface: ifname, Address: netip.MustParsePrefix(cidr)}
}

// cadeia: RB (gateway da VLAN 10) -> SW1 -> SW2 (porta de acesso).
func cadeia() *model.View {
	return &model.View{
		Devices: []model.Device{{Name: "RB"}, {Name: "SW1"}, {Name: "SW2"}},
		Interfaces: []model.Interface{
			{Device: "RB", Name: "vlan10"}, trunk("RB", "ether1", 10),
			trunk("SW1", "ge1", 10), trunk("SW1", "ge2", 10),
			trunk("SW2", "ge1", 10), access("SW2", "ge5", 10),
		},
		Links: []model.Link{link("RB", "ether1", "SW1", "ge1"), link("SW1", "ge2", "SW2", "ge1")},
		VLANs: []model.VLAN{{ID: 10, Name: "clientes"}},
		IPs:   []model.IPAddr{gw("RB", "vlan10", "10.10.0.1/24")},
	}
}

func path(t *testing.T, ps []Path, v uint16) Path {
	t.Helper()
	for _, p := range ps {
		if p.VLAN == v {
			return p
		}
	}
	require.Failf(t, "caminho ausente", "VLAN %d", v)
	return Path{}
}

func TestCaminhoCompleto(t *testing.T) {
	p := path(t, Compute(cadeia(), nil), 10)
	assert.Equal(t, StatusComplete, p.Status)
	assert.Equal(t, "clientes", p.Name)
	assert.Equal(t, []model.VLANOrigin{{VLAN: 10, Device: "RB", Interface: "vlan10", Kind: model.OriginGateway}}, p.Origins)
	assert.Equal(t, []Hop{
		{Device: "SW1", InIf: "ge1", From: "RB", OutIf: "ether1", Tagged: true},
		{Device: "SW2", InIf: "ge1", From: "SW1", OutIf: "ge2", Tagged: true},
	}, p.Hops)
	assert.False(t, p.Loop)
	assert.Empty(t, p.Unreached)
	assert.Empty(t, p.Reasons)
}

func TestCaminhoQuebrado(t *testing.T) {
	v := cadeia()
	// SW1 não deixa a VLAN 10 passar para o SW2.
	v.Interfaces[3] = trunk("SW1", "ge2", 20)
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusBroken, p.Status)
	assert.Equal(t, []string{"SW2"}, p.Unreached)
	assert.Len(t, p.Hops, 1)
}

func TestSemOrigem(t *testing.T) {
	v := cadeia()
	v.IPs = nil
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusNoOrigin, p.Status)
	assert.Empty(t, p.Hops)
	assert.Equal(t, []string{"RB", "SW1", "SW2"}, p.Unreached)
}

func TestMultiplasOrigens(t *testing.T) {
	v := cadeia()
	v.Interfaces = append(v.Interfaces, model.Interface{Device: "SW2", Name: "Vlanif10"})
	v.IPs = append(v.IPs, gw("SW2", "Vlanif10", "10.10.0.2/24"))
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusMultiOrigin, p.Status)
	assert.Len(t, p.Origins, 2)
	assert.Empty(t, p.Unreached)
}

func TestLaco(t *testing.T) {
	v := cadeia()
	// SW2 volta ao RB por outro caminho.
	v.Interfaces = append(v.Interfaces, trunk("SW2", "ge2", 10), trunk("RB", "ether2", 10))
	v.Links = append(v.Links, link("SW2", "ge2", "RB", "ether2"))
	p := path(t, Compute(v, nil), 10)
	assert.True(t, p.Loop)
	assert.Equal(t, StatusComplete, p.Status, "laço é finding (M6.2), não muda o status")
}

func TestEnlacesParalelosNaoSaoLaco(t *testing.T) {
	v := cadeia()
	v.Interfaces = append(v.Interfaces, trunk("RB", "ether2", 10), trunk("SW1", "ge3", 10))
	v.Links = append(v.Links, link("RB", "ether2", "SW1", "ge3"))
	p := path(t, Compute(v, nil), 10)
	assert.False(t, p.Loop)
	assert.Len(t, p.Hops, 2)
}

func TestPontaSemDadoDeVLANDeixaParcial(t *testing.T) {
	v := cadeia()
	// OLT no fim: a porta dela não informa VLAN por SNMP.
	v.Devices = append(v.Devices, model.Device{Name: "OLT"})
	v.Interfaces = append(v.Interfaces, trunk("SW2", "ge2", 10), model.Interface{Device: "OLT", Name: "gei_1/3/1"})
	v.Links = append(v.Links, link("SW2", "ge2", "OLT", "gei_1/3/1"))
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusPartial, p.Status)
	require.Len(t, p.Reasons, 1)
	assert.Contains(t, p.Reasons[0], "OLT|gei_1/3/1")
	last := p.Hops[len(p.Hops)-1]
	assert.Equal(t, "OLT", last.Device)
	assert.True(t, last.Unverified)
}

func TestNativaNoTrunkVaiSemTag(t *testing.T) {
	v := cadeia()
	v.Interfaces[1] = model.Interface{Device: "RB", Name: "ether1", Mode: model.ModeTagged, NativeVLAN: vid(10), TaggedVLANs: []uint16{20}}
	v.Interfaces[2] = model.Interface{Device: "SW1", Name: "ge1", Mode: model.ModeTaggedAll, NativeVLAN: vid(10)}
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusComplete, p.Status)
	assert.False(t, p.Hops[0].Tagged)
}

func TestOrigemDeclarada(t *testing.T) {
	v := cadeia()
	v.IPs = nil
	decl := []model.VLANOrigin{{VLAN: 10, Device: "RB", Interface: "ether1", Kind: model.OriginPPPoE}}
	p := path(t, Compute(v, decl), 10)
	assert.Equal(t, StatusComplete, p.Status)
	assert.Equal(t, decl, p.Origins)
	// Origem declarada de uma VLAN que nenhuma porta carrega também vira caminho.
	decl = append(decl, model.VLANOrigin{VLAN: 99, Device: "RB", Interface: "ether9", Kind: model.OriginDeclarada})
	assert.Equal(t, StatusComplete, path(t, Compute(v, decl), 99).Status)
}

func TestDeterministico(t *testing.T) {
	v := cadeia()
	a := Compute(v, nil)
	// Mesma visão em outra ordem dá o mesmo resultado (R3).
	v.Links[0], v.Links[1] = v.Links[1], v.Links[0]
	v.Interfaces[0], v.Interfaces[5] = v.Interfaces[5], v.Interfaces[0]
	assert.Equal(t, a, Compute(v, nil))
}

func TestVIDDoNome(t *testing.T) {
	for name, want := range map[string]uint16{
		"Vlanif10": 10, "vlanif 200": 200, "vlan10": 10, "Vlan 4094": 4094, "vlan.30": 30, "ether1.100": 100, "Eth-Trunk1.300": 300,
	} {
		got, ok := VIDFromName(name)
		assert.True(t, ok, name)
		assert.Equal(t, want, got, name)
	}
	for _, name := range []string{"vlan-clientes", "ether1", "Vlanif0", "vlan4095", "gei_1/3/1", "LoopBack0"} {
		_, ok := VIDFromName(name)
		assert.False(t, ok, name)
	}
}

func TestOrigemComPortaSemDadoDeVLANSegueSeOOutroLadoConfirma(t *testing.T) {
	v := cadeia()
	// RB por SNMP sem VLANs nas portas físicas (RouterOS sem Q-BRIDGE).
	v.Interfaces[1] = model.Interface{Device: "RB", Name: "ether1"}
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusPartial, p.Status)
	assert.Empty(t, p.Unreached)
	require.Len(t, p.Reasons, 1)
	assert.Contains(t, p.Reasons[0], "RB|ether1")
	assert.Len(t, p.Hops, 2)
	assert.True(t, p.Hops[0].Tagged, "a tag vem da ponta que informa")
}

func TestDeviceNaoVerificadoNaoContaComoNaoAlcancado(t *testing.T) {
	v := cadeia()
	// A porta do enlace na OLT não informa VLANs, outra porta dela informa.
	v.Devices = append(v.Devices, model.Device{Name: "OLT"})
	v.Interfaces = append(v.Interfaces, trunk("SW2", "ge2", 10), model.Interface{Device: "OLT", Name: "gei_1/3/1"}, trunk("OLT", "gei_1/3/2", 10))
	v.Links = append(v.Links, link("SW2", "ge2", "OLT", "gei_1/3/1"))
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusPartial, p.Status)
	assert.Empty(t, p.Unreached)
}

func TestDeviceAlcancadoDepoisDeixaDeSerNaoVerificado(t *testing.T) {
	v := cadeia()
	// Dois enlaces RB-SW1; o primeiro (ether0) cai numa porta sem dado de VLAN.
	v.Interfaces = append(v.Interfaces, trunk("RB", "ether0", 10), model.Interface{Device: "SW1", Name: "ge0"})
	v.Links = append(v.Links, link("RB", "ether0", "SW1", "ge0"))
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusComplete, p.Status)
	assert.Empty(t, p.Reasons)
	require.Len(t, p.Hops, 2)
	for _, h := range p.Hops {
		assert.False(t, h.Unverified, h.Device)
	}
}

func TestOrigensVizinhasNaoSaoLaco(t *testing.T) {
	v := cadeia()
	// Par VRRP: RB e SW1 com interface de VLAN, ligados entre si.
	v.Interfaces = append(v.Interfaces, model.Interface{Device: "SW1", Name: "Vlanif10"})
	v.IPs = append(v.IPs, gw("SW1", "Vlanif10", "10.10.0.2/24"))
	p := path(t, Compute(v, nil), 10)
	assert.Equal(t, StatusMultiOrigin, p.Status)
	assert.False(t, p.Loop)
}

func TestOrigemDeclaradaCasaNomeComoEntreFontes(t *testing.T) {
	v := cadeia()
	v.IPs = nil
	v.Devices[0].Platform = model.PlatformRouterOSv7
	decl := []model.VLANOrigin{{VLAN: 10, Device: "rb.inet.local", Interface: "ether1", Kind: model.OriginPPPoE}}
	p := path(t, Compute(v, decl), 10)
	assert.Equal(t, StatusComplete, p.Status)
	require.Len(t, p.Origins, 1)
	assert.Equal(t, "RB", p.Origins[0].Device, "nome da visão")

	decl = []model.VLANOrigin{{VLAN: 10, Device: "RB-NAO-EXISTE", Kind: model.OriginDeclarada}}
	p = path(t, Compute(v, decl), 10)
	assert.Equal(t, StatusNoOrigin, p.Status)
	require.NotEmpty(t, p.Reasons)
	assert.Contains(t, p.Reasons[0], "RB-NAO-EXISTE")
}
