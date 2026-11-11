package main

import (
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Todos os valores "reais" deste teste são inventados.

func TestIPMapeadoPorRedeEConsistente(t *testing.T) {
	a := New()
	x := a.String(Auto, "10.9.8.7")
	y := a.String(Auto, "10.9.8.1")
	z := a.String(Keep, "10.9.7.1")
	assert.Equal(t, "192.0.2.7", x)
	assert.Equal(t, "192.0.2.1", y, "mesma /24 real vira a mesma /24 fictícia")
	assert.Equal(t, "198.51.100.1", z)
	assert.Equal(t, x, a.String(Keep, "10.9.8.7"), "mesmo IP, mesmo valor em qualquer campo")
	assert.Equal(t, "192.0.2.0/24", a.String(Keep, "10.9.8.0/24"))
}

func TestIPsSemInformacaoSaoMantidos(t *testing.T) {
	a := New()
	for _, s := range []string{"0.0.0.0", "127.0.0.1", "255.255.255.0", "255.255.255.255", "224.0.0.5"} {
		assert.Equal(t, s, a.String(Auto, s))
	}
}

func TestIPDentroDeTextoEMapeado(t *testing.T) {
	a := New()
	out := a.String(Keep, "uplink para 10.1.1.10 e 10.1.1.2")
	assert.Equal(t, "uplink para 192.0.2.10 e 192.0.2.2", out)
}

func TestFaixasFicticiasAlemDasDeDocumentacao(t *testing.T) {
	n := fakeNet(3)
	assert.True(t, FakeIPv4(netip.AddrFrom4([4]byte{n[0], n[1], n[2], 1})))
	assert.True(t, FakeIPv4(netip.MustParseAddr("198.19.255.1")))
	assert.False(t, FakeIPv4(netip.MustParseAddr("10.0.0.1")))
}

func TestMACMantemNotacao(t *testing.T) {
	a := New()
	assert.Equal(t, "02:00:00:00:00:01", a.String(MAC, "aa:bb:cc:dd:ee:01"))
	assert.Equal(t, "0200-0000-0001", a.String(MAC, "AABB-CCDD-EE01"), "mesmo MAC em outra notação")
	assert.Equal(t, "020000000002", a.String(MAC, "aabbccddee02"))
	assert.Equal(t, "02-00-00-00-00-03", a.String(Auto, "aa-bb-cc-dd-ee-03"))
}

func TestNomeIgnoraCaixaEDominio(t *testing.T) {
	a := New()
	assert.Equal(t, "DEV-01", a.String(Hostname, "SW-ALFA-01"))
	assert.Equal(t, "dev-01.exemplo.net", a.String(Hostname, "sw-alfa-01.empresa.com.br"))
	assert.Equal(t, "DEV-02", a.String(Hostname, "OLT-BETA"))
	assert.Equal(t, "MikroTik", a.String(Hostname, "MikroTik"), "nome de fábrica é mantido")
}

func TestR10_SegredosRedigidos(t *testing.T) {
	a := New()
	in := map[string]any{"community": "comunidade-ficticia", "authpass": "senha", "authlevel": "noAuthNoPriv", "snmpEngineID": json.Number("8000")}
	out := a.Walk(in, librenmsDevice).(map[string]any)
	assert.Equal(t, Redacted, out["community"])
	assert.Equal(t, Redacted, out["authpass"])
	assert.Equal(t, Redacted, out["snmpEngineID"])
	assert.Equal(t, "noAuthNoPriv", out["authlevel"])
}

func TestCoordenadasRemovidas(t *testing.T) {
	out := New().Walk(map[string]any{"lat": json.Number("-8.05"), "lng": "-34.9"}, librenmsDevice).(map[string]any)
	assert.Nil(t, out["lat"])
	assert.Nil(t, out["lng"])
}

func TestNomeDeVLANGenericoMantido(t *testing.T) {
	a := New()
	assert.Equal(t, "default", a.String(VLANName, "default"))
	assert.Equal(t, "VLAN 10", a.String(VLANName, "VLAN 10"))
	assert.Equal(t, "vlan-1", a.String(VLANName, "CLIENTE-FICTICIO"))
}

func TestScrubTrocaNomeDentroDeTextoMantido(t *testing.T) {
	a := New()
	v := a.Walk(map[string]any{"name": "SW-ALFA-01", "description": "Switch SW-ALFA-01 serial ABC12345", "serial": "ABC12345"}, netdiscoDevice)
	out := a.Scrub(v).(map[string]any)
	assert.Equal(t, "Switch DEV-01 serial SN00000001", out["description"])
	b, err := encode(out)
	require.NoError(t, err)
	assert.Empty(t, a.Leaks(string(b)))
}

func TestLeaksDetectaValorReal(t *testing.T) {
	a := New()
	a.String(Auto, "10.9.8.7")
	a.String(Hostname, "SW-ALFA-01")
	a.String(MAC, "aa:bb:cc:dd:ee:01")
	assert.Equal(t, []string{"10.9.8.7"}, a.Leaks(`{"x": "10.9.8.7"}`))
	assert.Empty(t, a.Leaks(`{"x": "10.9.8.70"}`), "IP comparado como palavra inteira")
	assert.Equal(t, []string{"SW-ALFA-01"}, a.Leaks(`{"x": "sw-alfa-01"}`))
	assert.Equal(t, []string{"aabbccddee01"}, a.Leaks(`{"x": "AABB.CCDD.EE01"}`))
}

func TestDescricaoNaoEReescritaNoNomeDeInterface(t *testing.T) {
	a := New()
	v := a.Walk([]any{
		map[string]any{"ifName": "GigabitEthernet0/0/1", "ifAlias": "GigabitEthernet0/0/1"},
	}, librenmsPorts)
	out := a.Scrub(v).([]any)[0].(map[string]any)
	assert.Equal(t, "GigabitEthernet0/0/1", out["ifName"])
	assert.Equal(t, "texto-1", out["ifAlias"])
}

func TestDescricaoIgualANomeDeInterfaceEMantida(t *testing.T) {
	a := New()
	in := []any{map[string]any{"ifName": "ether1", "ifAlias": "ether1"}, map[string]any{"ifName": "ether2", "ifAlias": "CLIENTE-FICTICIO"}}
	a.Learn(in)
	out := a.Walk(in, librenmsPorts).([]any)
	assert.Equal(t, "ether1", out[0].(map[string]any)["ifAlias"])
	assert.Equal(t, "texto-1", out[1].(map[string]any)["ifAlias"])
}

func TestScrubTrocaMACEmbutido(t *testing.T) {
	a := New()
	a.String(MAC, "aabbccddee01")
	out := a.Scrub(map[string]any{"entPhysicalMfgDate": "0xAABBCCDDEE01"}).(map[string]any)
	assert.Equal(t, "0x020000000001", out["entPhysicalMfgDate"])
}

func TestNomeDeInterfaceLivreEMapeado(t *testing.T) {
	a := New()
	for _, n := range []string{"GigabitEthernet0/0/1", "100GE0/0/1", "Eth-Trunk1.100", "gpon_1/2/1", "gpon_olt-1/1/1",
		"gigabit-ethernet-1/1/8", "ether1", "SW_XG-0/6", "268435456", "Mng1", "lo"} {
		assert.Equal(t, n, a.String(IfName, n), n)
	}
	assert.Equal(t, "if-1", a.String(IfName, "UPLINK_CLIENTE-FICTICIO"))
	assert.Equal(t, "if-1", a.String(IfName, "UPLINK_CLIENTE-FICTICIO"), "consistente")
	assert.Equal(t, "if-2", a.String(IfName, "vlan25-pppoe"))
}

func TestDescricaoIgualANomeLivreNaoEMantida(t *testing.T) {
	a := New()
	in := []any{map[string]any{"ifName": "UPLINK_CLIENTE-FICTICIO", "ifAlias": "UPLINK_CLIENTE-FICTICIO"}}
	a.Learn(in)
	out := a.Scrub(a.Walk(in, librenmsPorts)).([]any)[0].(map[string]any)
	assert.Equal(t, "if-1", out["ifName"])
	assert.Equal(t, "texto-1", out["ifAlias"])
}

func TestOIDNaoEConfundidoComIP(t *testing.T) {
	a := New()
	assert.Equal(t, ".1.3.6.1.4.1.2011.2.23.607", a.String(Keep, ".1.3.6.1.4.1.2011.2.23.607"))
	assert.Equal(t, "enterprises.3709.1.2.137", a.String(Keep, "enterprises.3709.1.2.137"))
	assert.Equal(t, "ip 192.0.2.9.", a.String(Keep, "ip 10.0.0.9."), "ponto final de frase não impede")
}

func TestIPv6EMACComHifenOuPontoNoTexto(t *testing.T) {
	a := New()
	out := a.String(Keep, "uplink 2804:abcd::1 via aabb.ccdd.ee01 e aa-bb-cc-dd-ee-02, versão 5.170, 12:07:33")
	assert.NotContains(t, out, "2804:abcd")
	assert.NotContains(t, out, "aabb.ccdd")
	assert.NotContains(t, out, "aa-bb-cc")
	assert.Contains(t, out, "2001:db8::")
	assert.Contains(t, out, "versão 5.170, 12:07:33", "versões e horas ficam")
}
