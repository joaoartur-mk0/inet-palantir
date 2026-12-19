package normalize

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func ifRef(dev, name string) model.IfRef { return model.IfRef{Device: dev, Interface: name} }

func swIfs(dev string, names ...string) []model.Interface {
	var out []model.Interface
	for _, n := range names {
		out = append(out, model.Interface{Device: dev, Name: n, Type: "ethernetCsmacd"})
	}
	return out
}

// Os dois lados do mesmo cabo: um sem a porta remota (o Netdisco às vezes
// não a recebe), o outro completo. Viram um enlace só, visto pelos dois lados.
func TestR9_PortaRemotaVaziaCasaComOutroLado(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links: []model.Link{{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "")}}}
	sw2 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-02", "192.0.2.2")},
		Links: []model.Link{{A: ifRef("SW-02", "GigabitEthernet0/0/2"), B: ifRef("SW-01", "GigabitEthernet0/0/1")}}}

	v := Merge(sw1, sw2)

	require.Len(t, v.Links, 1)
	l := v.Links[0]
	assert.Equal(t, ifRef("SW-01", "GigabitEthernet0/0/1"), l.A)
	assert.Equal(t, ifRef("SW-02", "GigabitEthernet0/0/2"), l.B)
	assert.True(t, l.BothSides)
}

// O LLDP anuncia a descrição da porta no lugar do nome: a porta não existe
// no vizinho, e o outro lado diz qual é.
func TestR9_PortaAnunciadaComOutroNomeCasaComOutroLado(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Interfaces: swIfs("SW-01", "GigabitEthernet0/0/1"),
		Links:      []model.Link{{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "uplink sw-01")}}}
	sw2 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-02", "192.0.2.2")},
		Interfaces: swIfs("SW-02", "GigabitEthernet0/0/2"),
		Links:      []model.Link{{A: ifRef("SW-02", "GigabitEthernet0/0/2"), B: ifRef("SW-01", "GigabitEthernet0/0/1")}}}

	v := Merge(sw1, sw2)

	require.Len(t, v.Links, 1)
	assert.Equal(t, ifRef("SW-02", "GigabitEthernet0/0/2"), v.Links[0].B)
	assert.True(t, v.Links[0].BothSides)
}

// Com duas portas do vizinho apontando para a mesma porta local, não há
// como saber qual é: a porta vazia fica vazia.
func TestMergePortaVaziaAmbiguaNaoEPreenchida(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links: []model.Link{{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "")}}}
	sw2 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-02", "192.0.2.2")},
		Links: []model.Link{
			{A: ifRef("SW-02", "GigabitEthernet0/0/2"), B: ifRef("SW-01", "GigabitEthernet0/0/1")},
			{A: ifRef("SW-02", "GigabitEthernet0/0/3"), B: ifRef("SW-01", "GigabitEthernet0/0/1")},
		}}

	v := Merge(sw1, sw2)

	var empty int
	for _, l := range v.Links {
		if l.A.Interface == "" || l.B.Interface == "" {
			empty++
		}
	}
	assert.Equal(t, 1, empty)
}

// Porta anunciada que existe no vizinho não é trocada pelo que o outro
// lado diz.
func TestMergePortaRemotaExistenteNaoETrocada(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Interfaces: swIfs("SW-01", "GigabitEthernet0/0/1"),
		Links:      []model.Link{{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "GigabitEthernet0/0/5")}}}
	sw2 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-02", "192.0.2.2")},
		Interfaces: swIfs("SW-02", "GigabitEthernet0/0/2", "GigabitEthernet0/0/5"),
		Links:      []model.Link{{A: ifRef("SW-02", "GigabitEthernet0/0/2"), B: ifRef("SW-01", "GigabitEthernet0/0/1")}}}

	v := Merge(sw1, sw2)

	var remotes []string
	for _, l := range v.Links {
		remotes = append(remotes, refKey(l.A)+"~"+refKey(l.B))
	}
	assert.Contains(t, remotes, "SW-01|GigabitEthernet0/0/1~SW-02|GigabitEthernet0/0/5")
}

// Uma fonte sem a porta remota e outra com ela não discordam: fica a porta
// informada, sem divergência.
func TestR9_PortaVaziaNaoEDivergenciaComPortaCompleta(t *testing.T) {
	local := ifRef("SW-01", "GigabitEthernet0/0/1")
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links: []model.Link{{A: local, B: ifRef("SW-02", "")}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links: []model.Link{{A: local, B: ifRef("SW-02", "GigabitEthernet0/0/2"), Source: model.LinkLLDP}}}

	v := Merge(nd, ln)

	require.Len(t, v.Links, 1)
	assert.Equal(t, ifRef("SW-02", "GigabitEthernet0/0/2"), v.Links[0].B)
	assert.Equal(t, []model.Origin{model.OriginLibreNMS, model.OriginNetdisco}, v.Links[0].Origins)
	assert.Nil(t, findDiv(v, "link", "SW-01|GigabitEthernet0/0/1", "neighbor"))
}

// Uma porta física com dois vizinhos: o enlace confirmado pelos dois lados
// fica, o outro sai, e a escolha vai para a planilha (R9).
func TestR9_PortaEmDoisEnlacesFicaOConfirmado(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Interfaces: swIfs("SW-01", "GigabitEthernet0/0/1"),
		Links: []model.Link{
			{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "GigabitEthernet0/0/2")},
			{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-03", "GigabitEthernet0/0/9")},
		}}
	sw2 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-02", "192.0.2.2")},
		Links: []model.Link{{A: ifRef("SW-02", "GigabitEthernet0/0/2"), B: ifRef("SW-01", "GigabitEthernet0/0/1")}}}
	sw3 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-03", "192.0.2.3")}}

	v := Merge(sw1, sw2, sw3)

	require.Len(t, v.Links, 1)
	assert.Equal(t, ifRef("SW-02", "GigabitEthernet0/0/2"), v.Links[0].B)
	d := findDiv(v, "link", "SW-01|GigabitEthernet0/0/1", "neighbors")
	require.NotNil(t, d)
	assert.Equal(t, "SW-02|GigabitEthernet0/0/2", d.Chosen.Value)
	assert.Len(t, d.Candidates, 2)
}

// Sem enlace confirmado, todos ficam (nenhum vira cabo) e a porta vai para
// a planilha: um switch não gerenciado no meio, por exemplo.
func TestR9_PortaComVariosVizinhosSemConfirmacaoViraDivergencia(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Interfaces: swIfs("SW-01", "GigabitEthernet0/0/1"),
		Links: []model.Link{
			{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "GigabitEthernet0/0/2")},
			{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-03", "GigabitEthernet0/0/9")},
		}}

	v := Merge(sw1)

	assert.Len(t, v.Links, 2)
	d := findDiv(v, "link", "SW-01|GigabitEthernet0/0/1", "neighbors")
	require.NotNil(t, d)
	assert.Empty(t, d.Chosen.Value)
}

// Interface virtual (VLAN, VPLS, bridge) vê vários vizinhos no mesmo
// domínio L2: não é divergência.
func TestMergeInterfaceVirtualComVariosVizinhosNaoEDivergencia(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("RB-01", "192.0.2.1")},
		Interfaces: []model.Interface{{Device: "RB-01", Name: "vpls-300", Type: "propVirtual"}},
		Links: []model.Link{
			{A: ifRef("RB-01", "vpls-300"), B: ifRef("RB-02", "if-1")},
			{A: ifRef("RB-01", "vpls-300"), B: ifRef("RB-03", "if-1")},
		}}

	v := Merge(sw1)

	assert.Len(t, v.Links, 2)
	assert.Nil(t, findDiv(v, "link", "RB-01|vpls-300", "neighbors"))
}

func TestVirtualInterface(t *testing.T) {
	for _, c := range []struct {
		typ, name string
		want      bool
	}{
		{"propVirtual", "vpls-300", true},
		{"", "vlan-300", true},
		{"", "Vlanif10", true},
		{"", "vpls-300", true},
		{"", "GigabitEthernet0/0/1.100", true},
		{"l2vlan", "x", true},
		{"bridge", "bridge1", true},
		{"", "eoip-tunnel1", true},
		{"", "LoopBack0", true},
		{"ethernetCsmacd", "ether1", false},
		{"", "sfp-sfpplus1", false},
		{"", "GigabitEthernet0/0/1", false},
		{"ieee8023adLag", "Eth-Trunk1", false},
		{"", "", false},
	} {
		assert.Equal(t, c.want, VirtualInterface(c.typ, c.name), "%s %s", c.typ, c.name)
	}
}

func TestVirtualInterfaceLAGDoHuaweiNaoELogica(t *testing.T) {
	assert.False(t, VirtualInterface("propVirtual", "Eth-Trunk1"))
	assert.True(t, VirtualInterface("propVirtual", "Eth-Trunk1.100"))
}

// A base de um rádio ponto-multiponto vê várias estações na mesma wlan:
// nenhuma sai, mesmo com só uma confirmada pelos dois lados.
func TestMergeRadioPontoMultipontoMantemAsEstacoes(t *testing.T) {
	ap := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("AP-01", "192.0.2.1")},
		Interfaces: []model.Interface{{Device: "AP-01", Name: "wlan1", Type: "ieee80211"}},
		Links: []model.Link{
			{A: ifRef("AP-01", "wlan1"), B: ifRef("CPE-01", "wlan1")},
			{A: ifRef("AP-01", "wlan1"), B: ifRef("CPE-02", "wlan1")},
		}}
	cpe := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("CPE-01", "192.0.2.2")},
		Links: []model.Link{{A: ifRef("CPE-01", "wlan1"), B: ifRef("AP-01", "wlan1")}}}

	v := Merge(ap, cpe)

	assert.Len(t, v.Links, 2)
	assert.Nil(t, findDiv(v, "link", "AP-01|wlan1", "neighbors"))
}

// A divergência de uma porta não cita o enlace que outra porta descartou.
func TestMergeDivergenciaSoComEnlacesQueFicaram(t *testing.T) {
	sw1 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Interfaces: swIfs("SW-01", "GigabitEthernet0/0/1"),
		Links: []model.Link{
			{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-02", "GigabitEthernet0/0/2")},
			{A: ifRef("SW-01", "GigabitEthernet0/0/1"), B: ifRef("SW-03", "GigabitEthernet0/0/9")},
		}}
	sw2 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-02", "192.0.2.2")},
		Links: []model.Link{{A: ifRef("SW-02", "GigabitEthernet0/0/2"), B: ifRef("SW-01", "GigabitEthernet0/0/1")}}}
	// SW-03 Gi0/0/9 vê também o SW-04: sem o enlace descartado, fica um só.
	sw3 := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-03", "192.0.2.3")},
		Links: []model.Link{{A: ifRef("SW-03", "GigabitEthernet0/0/9"), B: ifRef("SW-04", "GigabitEthernet0/0/1")}}}

	v := Merge(sw1, sw2, sw3)

	assert.Nil(t, findDiv(v, "link", "SW-03|GigabitEthernet0/0/9", "neighbors"))
}
