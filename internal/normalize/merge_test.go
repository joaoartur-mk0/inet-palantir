package normalize

import (
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

var (
	t0 = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	t1 = t0.Add(time.Minute)
)

func ptr[T any](v T) *T { return &v }

func swDevice(name string, ip string) model.Device {
	return model.Device{Name: name, Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr(ip)}
}

func obs(src model.Origin, at time.Time, devs []model.Device, ifs []model.Interface) *model.Observation {
	return &model.Observation{Source: src, At: at, Devices: devs, Interfaces: ifs}
}

func findIf(t *testing.T, v *model.View, dev, name string) model.Interface {
	t.Helper()
	for _, i := range v.Interfaces {
		if i.Device == dev && i.Name == name {
			return i
		}
	}
	require.Failf(t, "interface não encontrada", "%s %s em %v", dev, name, v.Interfaces)
	return model.Interface{}
}

func findDiv(v *model.View, kind, key, field string) *model.Divergence {
	for i, d := range v.Divergences {
		if d.Kind == kind && d.Key == key && d.Field == field {
			return &v.Divergences[i]
		}
	}
	return nil
}

func TestR9_NetdiscoVenceEmVLAN(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{swDevice("SW-01", "192.0.2.2")},
		[]model.Interface{{Device: "SW-01", Name: "GE0/0/1", NativeVLAN: ptr[uint16](10), TaggedVLANs: []uint16{20, 30}, Mode: model.ModeTagged}})
	ln := obs(model.OriginLibreNMS, t1, []model.Device{swDevice("SW-01", "192.0.2.2")},
		[]model.Interface{{Device: "SW-01", Name: "GigabitEthernet0/0/1", NativeVLAN: ptr[uint16](1), TaggedVLANs: []uint16{20}}})

	v := Merge(nd, ln)

	i := findIf(t, v, "SW-01", "GigabitEthernet0/0/1")
	assert.Equal(t, uint16(10), *i.NativeVLAN)
	assert.Equal(t, []uint16{20, 30}, i.TaggedVLANs)
	assert.Equal(t, model.OriginNetdisco, i.FieldOrigins["native_vlan"])
	d := findDiv(v, "interface", "SW-01|GigabitEthernet0/0/1", "native_vlan")
	require.NotNil(t, d, "divergência registrada")
	assert.Equal(t, "especialista", d.Reason)
	assert.Equal(t, "10", d.Chosen.Value)
	assert.Len(t, d.Candidates, 2)
	require.NotNil(t, findDiv(v, "interface", "SW-01|GigabitEthernet0/0/1", "tagged_vlans"))
}

func TestR9_LibreNMSVenceEmEstado(t *testing.T) {
	nd := obs(model.OriginNetdisco, t1, []model.Device{swDevice("SW-01", "192.0.2.2")},
		[]model.Interface{{Device: "SW-01", Name: "GigabitEthernet0/0/1", OperUp: ptr(false), SpeedMbps: 100}})
	ln := obs(model.OriginLibreNMS, t0, []model.Device{swDevice("SW-01", "192.0.2.2")},
		[]model.Interface{{Device: "SW-01", Name: "GigabitEthernet0/0/1", OperUp: ptr(true), SpeedMbps: 1000}})

	v := Merge(nd, ln)

	i := findIf(t, v, "SW-01", "GigabitEthernet0/0/1")
	assert.True(t, *i.OperUp, "LibreNMS vence mesmo sendo mais antigo")
	assert.Equal(t, int64(1000), i.SpeedMbps)
	assert.Equal(t, model.OriginLibreNMS, i.FieldOrigins["oper_up"])
	d := findDiv(v, "interface", "SW-01|GigabitEthernet0/0/1", "oper_up")
	require.NotNil(t, d)
	assert.Equal(t, "especialista", d.Reason)
}

func TestR9_LeituraDiretaVenceEspecialista(t *testing.T) {
	nd := obs(model.OriginNetdisco, t1, []model.Device{{Name: "RB-01", Platform: model.PlatformRouterOSv7}},
		[]model.Interface{{Device: "RB-01", Name: "ether1", TaggedVLANs: []uint16{10}}})
	rb := obs(model.CollectorOrigin("routeros"), t0, []model.Device{{Name: "RB-01", Platform: model.PlatformRouterOSv7}},
		[]model.Interface{{Device: "RB-01", Name: "ether1", TaggedVLANs: []uint16{10, 20}}})

	v := Merge(nd, rb)

	i := findIf(t, v, "RB-01", "ether1")
	assert.Equal(t, []uint16{10, 20}, i.TaggedVLANs)
	assert.Equal(t, model.CollectorOrigin("routeros"), i.FieldOrigins["tagged_vlans"])
	d := findDiv(v, "interface", "RB-01|ether1", "tagged_vlans")
	require.NotNil(t, d)
	assert.Equal(t, "leitura direta", d.Reason)
}

func TestR9_SemEspecialistaVenceOMaisRecente(t *testing.T) {
	// Site não é assunto de especialista: vence o dado mais recente.
	nd := obs(model.OriginNetdisco, t1, []model.Device{{Name: "SW-01", Site: "POP-B"}}, nil)
	ln := obs(model.OriginLibreNMS, t0, []model.Device{{Name: "SW-01", Site: "POP-A"}}, nil)

	v := Merge(ln, nd)

	require.Len(t, v.Devices, 1)
	assert.Equal(t, "POP-B", v.Devices[0].Site)
	d := findDiv(v, "device", "SW-01", "site")
	require.NotNil(t, d)
	assert.Equal(t, "mais recente", d.Reason)
}

func TestR9_DoisColetoresDiretosVaiParaOMaisRecente(t *testing.T) {
	a := obs(model.CollectorOrigin("routeros"), t0, nil, []model.Interface{{Device: "RB-01", Name: "ether1", Description: "antiga"}})
	b := obs(model.CollectorOrigin("ssh"), t1, nil, []model.Interface{{Device: "RB-01", Name: "ether1", Description: "nova"}})

	v := Merge(a, b)

	assert.Equal(t, "nova", findIf(t, v, "RB-01", "ether1").Description)
	assert.Equal(t, "mais recente", findDiv(v, "interface", "RB-01|ether1", "description").Reason)
}

func TestR9_ValoresIguaisNaoGeramDivergencia(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{swDevice("SW-01", "192.0.2.2")},
		[]model.Interface{{Device: "SW-01", Name: "GE0/0/1", OperUp: ptr(true), TaggedVLANs: []uint16{30, 20}}})
	ln := obs(model.OriginLibreNMS, t1, []model.Device{swDevice("sw-01.exemplo.net", "192.0.2.2")},
		[]model.Interface{{Device: "sw-01.exemplo.net", Name: "GigabitEthernet0/0/1", OperUp: ptr(true), TaggedVLANs: []uint16{20, 30}}})

	v := Merge(nd, ln)

	assert.Empty(t, v.Divergences, "mesma informação, ordem e grafia diferentes")
	require.Len(t, v.Interfaces, 1)
	assert.Equal(t, []uint16{20, 30}, v.Interfaces[0].TaggedVLANs)
}

func TestR9_CampoAusenteNaoEDivergencia(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, nil, []model.Interface{{Device: "SW-01", Name: "ether1"}})
	ln := obs(model.OriginLibreNMS, t1, nil, []model.Interface{{Device: "SW-01", Name: "ether1", OperUp: ptr(false), Description: "uplink"}})

	v := Merge(nd, ln)

	assert.Empty(t, v.Divergences)
	i := findIf(t, v, "SW-01", "ether1")
	assert.False(t, *i.OperUp)
	assert.Equal(t, "uplink", i.Description)
	assert.Equal(t, model.OriginLibreNMS, i.FieldOrigins["description"])
}

func TestMergeCasaDevicePorIPMesmoComNomeDiferente(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{swDevice("S6720|POP-B", "192.0.2.2")},
		[]model.Interface{{Device: "S6720|POP-B", Name: "GE0/0/1"}})
	ln := obs(model.OriginLibreNMS, t1, []model.Device{{Name: "SW-POP-B", MgmtIP: netip.MustParseAddr("192.0.2.2"), Serial: "SN1"}},
		[]model.Interface{{Device: "SW-POP-B", Name: "GigabitEthernet0/0/1", OperUp: ptr(true)}})

	v := Merge(nd, ln)

	require.Len(t, v.Devices, 1)
	dev := v.Devices[0]
	assert.Equal(t, "SN1", dev.Serial)
	assert.Equal(t, model.PlatformHuaweiVRP, dev.Platform)
	require.NotNil(t, findDiv(v, "device", dev.Name, "name"), "nomes diferentes viram divergência")
	require.Len(t, v.Interfaces, 1, "interfaces das duas fontes casadas sob o device mesclado")
	assert.Equal(t, dev.Name, v.Interfaces[0].Device)
}

func TestMergePortaPorIfIndex(t *testing.T) {
	// O Netdisco identifica as portas da OLT ZTE pelo ifIndex.
	olt := model.Device{Name: "OLT-01", Platform: model.PlatformZTEZXAN, MgmtIP: netip.MustParseAddr("192.0.2.3")}
	nd := obs(model.OriginNetdisco, t0, []model.Device{olt},
		[]model.Interface{{Device: "OLT-01", Name: "268435456", TaggedVLANs: []uint16{100}}})
	ln := obs(model.OriginLibreNMS, t1, []model.Device{olt},
		[]model.Interface{{Device: "OLT-01", Name: "gpon_1/1/1", IfIndex: 268435456, OperUp: ptr(true)}})

	v := Merge(nd, ln)

	require.Len(t, v.Interfaces, 1)
	i := v.Interfaces[0]
	assert.Equal(t, "gpon-olt_1/1/1", i.Name)
	assert.Equal(t, 268435456, i.IfIndex)
	assert.Equal(t, []uint16{100}, i.TaggedVLANs)
	assert.True(t, *i.OperUp)
}

func TestMergeEnlaceVistoDosDoisLados(t *testing.T) {
	a := model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}
	b := model.IfRef{Device: "SW-02", Interface: "GE0/0/2"}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1"), swDevice("SW-02", "192.0.2.2")},
		Links:   []model.Link{{A: a, B: b, Source: model.LinkLLDP}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1"), swDevice("SW-02", "192.0.2.2")},
		Links: []model.Link{{A: model.IfRef{Device: "SW-02", Interface: "GigabitEthernet0/0/2"},
			B: model.IfRef{Device: "SW-01", Interface: "GigabitEthernet0/0/1"}, Source: model.LinkLLDP}}}

	v := Merge(nd, ln)

	require.Len(t, v.Links, 1)
	l := v.Links[0]
	assert.Equal(t, model.IfRef{Device: "SW-01", Interface: "GigabitEthernet0/0/1"}, l.A)
	assert.Equal(t, model.IfRef{Device: "SW-02", Interface: "GigabitEthernet0/0/2"}, l.B)
	assert.True(t, l.BothSides)
	assert.Equal(t, t1, l.LastSeen)
	assert.Equal(t, []model.Origin{model.OriginLibreNMS, model.OriginNetdisco}, l.Origins)
}

func TestR9_VizinhoDivergenteNetdiscoVence(t *testing.T) {
	local := model.IfRef{Device: "SW-01", Interface: "GigabitEthernet0/0/1"}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links:   []model.Link{{A: local, B: model.IfRef{Device: "SW-02", Interface: "GigabitEthernet0/0/2"}, Source: model.LinkLLDP}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links:   []model.Link{{A: local, B: model.IfRef{Device: "SW-03", Interface: "GigabitEthernet0/0/9"}, Source: model.LinkLLDP}}}

	v := Merge(nd, ln)

	require.Len(t, v.Links, 1)
	assert.Equal(t, "SW-02", v.Links[0].B.Device)
	d := findDiv(v, "link", "SW-01|GigabitEthernet0/0/1", "neighbor")
	require.NotNil(t, d)
	assert.Equal(t, "especialista", d.Reason)
	assert.Equal(t, "SW-02|GigabitEthernet0/0/2", d.Chosen.Value)
}

func TestMergeVLANsEIPs(t *testing.T) {
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		VLANs:   []model.VLAN{{Device: "SW-01", ID: 10, Name: "gerencia"}, {Device: "SW-01", ID: 20}},
		IPs:     []model.IPAddr{{Device: "SW-01", Interface: "Vlanif10", Address: netip.MustParsePrefix("192.0.2.1/24")}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		VLANs:   []model.VLAN{{Device: "SW-01", ID: 10, Name: "GERENCIA-NOVA"}, {Device: "SW-01", ID: 30, Name: "x"}},
		IPs:     []model.IPAddr{{Device: "SW-01", Interface: "vlanif10", Address: netip.MustParsePrefix("192.0.2.1/24")}}}

	v := Merge(nd, ln)

	require.Len(t, v.VLANs, 3)
	assert.Equal(t, "gerencia", v.VLANs[0].Name, "Netdisco é o especialista em VLAN")
	assert.Equal(t, model.OriginNetdisco, v.VLANs[0].Origin)
	require.NotNil(t, findDiv(v, "vlan", "SW-01|10", "name"))
	require.Len(t, v.IPs, 1)
	assert.Equal(t, "Vlanif10", v.IPs[0].Interface)
}

func TestMergeDeterministico(t *testing.T) {
	mk := func() []*model.Observation {
		return []*model.Observation{
			obs(model.OriginNetdisco, t0, []model.Device{swDevice("SW-02", "192.0.2.2"), swDevice("SW-01", "192.0.2.1")},
				[]model.Interface{{Device: "SW-02", Name: "GE0/0/2", OperUp: ptr(false)}, {Device: "SW-01", Name: "GE0/0/1"}}),
			obs(model.OriginLibreNMS, t0, []model.Device{swDevice("SW-01", "192.0.2.1"), {Name: "SW-02", Site: "POP-A"}},
				[]model.Interface{{Device: "SW-01", Name: "GigabitEthernet0/0/1", Description: "a"}, {Device: "SW-02", Name: "GigabitEthernet0/0/2", OperUp: ptr(true)}}),
		}
	}
	o := mk()
	first, err := json.Marshal(Merge(o[0], o[1]))
	require.NoError(t, err)
	o = mk()
	second, err := json.Marshal(Merge(o[1], o[0]))
	require.NoError(t, err)
	assert.JSONEq(t, string(first), string(second), "a ordem das observações não muda o resultado")
}

func TestMergeEmpateTotalUsaOrdemDasFontes(t *testing.T) {
	// Mesma hora, nenhuma especialista: desempate estável pelo nome da fonte.
	a := obs(model.OriginNetdisco, t0, []model.Device{{Name: "SW-01", Site: "A"}}, nil)
	b := obs(model.OriginLibreNMS, t0, []model.Device{{Name: "SW-01", Site: "B"}}, nil)

	v := Merge(a, b)

	assert.Equal(t, "B", v.Devices[0].Site, "librenms < netdisco")
	assert.Equal(t, "ordem das fontes", findDiv(v, "device", "SW-01", "site").Reason)
}

func TestMergeFalhasESources(t *testing.T) {
	a := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{{Name: "SW-01"}},
		Failures: []model.Failure{{Device: "SW-09", Error: "timeout"}}}
	v := Merge(a, nil)
	assert.Equal(t, []model.Failure{{Device: "SW-09", Error: "timeout"}}, v.Failures)
	assert.Equal(t, []model.SourceInfo{{Source: model.OriginNetdisco, At: t0, Devices: 1}}, v.Sources)
}

func TestMergeEnlaceConcordanteNaoEDivergencia(t *testing.T) {
	l := model.Link{A: model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}, B: model.IfRef{Device: "SW-02", Interface: "GE0/0/2"}, Source: model.LinkLLDP}
	devs := []model.Device{swDevice("SW-01", "192.0.2.1"), swDevice("SW-02", "192.0.2.2")}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: devs, Links: []model.Link{l}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1, Devices: devs, Links: []model.Link{l}}

	v := Merge(nd, ln)

	assert.Empty(t, v.Divergences)
	require.Len(t, v.Links, 1)
	assert.False(t, v.Links[0].BothSides, "visto só do lado de SW-01")
	assert.Equal(t, []model.Origin{model.OriginLibreNMS, model.OriginNetdisco}, v.Links[0].Origins)
}

func TestMergeOrigensDeVLAN(t *testing.T) {
	o := &model.Observation{Source: model.CollectorOrigin("routeros"), At: t0,
		Devices: []model.Device{{Name: "rb-01", Platform: model.PlatformRouterOSv7}},
		Origins: []model.VLANOrigin{
			{VLAN: 25, Device: "rb-01", Interface: "vlan25 (pppoe)", Kind: model.OriginPPPoE},
			{VLAN: 25, Device: "RB-01", Interface: "vlan25", Kind: model.OriginPPPoE},
		}}

	v := Merge(o)

	assert.Equal(t, []model.VLANOrigin{{VLAN: 25, Device: "RB-01", Interface: "vlan25", Kind: model.OriginPPPoE}}, v.Origins)
}

func TestMergeMesmaInformacaoEmFormatoDiferenteNaoEDivergencia(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{{Name: "SW-01", Model: "s6720-50L-HI-48S", Version: "V200R019C10SPC500", Vendor: "huawei"}}, nil)
	ln := obs(model.OriginLibreNMS, t1, []model.Device{{Name: "SW-01", Model: "S6720-50L-HI-48S", Version: "5.170 (V200R019C10SPC500) [V200R019SPH058]", Vendor: "Huawei"}}, nil)

	v := Merge(nd, ln)

	assert.Empty(t, v.Divergences)
	d := v.Devices[0]
	assert.Equal(t, "S6720-50L-HI-48S", d.Model, "fica a grafia da fonte vencedora")
	assert.Equal(t, "5.170 (V200R019C10SPC500) [V200R019SPH058]", d.Version)
	assert.Equal(t, model.OriginLibreNMS, d.FieldOrigins["version"])

	other := obs(model.OriginNetdisco, t0, []model.Device{{Name: "SW-01", Version: "V200R021C00SPC100"}}, nil)
	v = Merge(other, ln)
	require.NotNil(t, findDiv(v, "device", "SW-01", "version"), "versão diferente continua sendo divergência")
}

func TestMergeNomePadraoDeVLANNaoEDivergencia(t *testing.T) {
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		VLANs: []model.VLAN{{Device: "SW-01", ID: 11, Name: "VLAN 0011"}, {Device: "SW-01", ID: 12, Name: "VLAN 0012"}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		VLANs: []model.VLAN{{Device: "SW-01", ID: 11, Name: "clientes"}, {Device: "SW-01", ID: 12, Name: "vlan12"}}}

	v := Merge(nd, ln)

	assert.Empty(t, v.Divergences)
	require.Len(t, v.VLANs, 2)
	assert.Equal(t, "clientes", v.VLANs[0].Name, "nome real vence o padrão do fabricante")
	assert.Equal(t, model.OriginLibreNMS, v.VLANs[0].Origin)
	assert.Equal(t, "VLAN 0012", v.VLANs[1].Name, "só nomes padrão: fica o do especialista")
	assert.True(t, defaultVLANName("vlan 12", 12))
	assert.False(t, defaultVLANName("VLAN 0013", 12))
}

func TestMergeIfIndexValeParaEnlacesIPsEPai(t *testing.T) {
	olt := model.Device{Name: "OLT-01", Platform: model.PlatformZTEZXAN, MgmtIP: netip.MustParseAddr("192.0.2.3")}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{olt},
		Interfaces: []model.Interface{{Device: "OLT-01", Name: "268435456", Parent: "268435999"}},
		Links:      []model.Link{{A: model.IfRef{Device: "OLT-01", Interface: "268435456"}, B: model.IfRef{Device: "SW-09", Interface: "ge1"}}},
		IPs:        []model.IPAddr{{Device: "OLT-01", Interface: "268435999", Address: netip.MustParsePrefix("192.0.2.3/24")}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1, Devices: []model.Device{olt},
		Interfaces: []model.Interface{{Device: "OLT-01", Name: "gpon_1/1/1", IfIndex: 268435456}, {Device: "OLT-01", Name: "smartgroup1", IfIndex: 268435999}},
		Links:      []model.Link{{A: model.IfRef{Device: "OLT-01", Interface: "gpon_1/1/1"}, B: model.IfRef{Device: "SW-09", Interface: "ge1"}}}}

	v := Merge(nd, ln)

	assert.Equal(t, "smartgroup1", findIf(t, v, "OLT-01", "gpon-olt_1/1/1").Parent)
	require.Len(t, v.Links, 1, "o mesmo enlace das duas fontes")
	assert.Equal(t, "gpon-olt_1/1/1", v.Links[0].A.Interface)
	require.Len(t, v.IPs, 1)
	assert.Equal(t, "smartgroup1", v.IPs[0].Interface)
	assert.Empty(t, v.Divergences)
}

func TestR9_SemVLANTaggedDoEspecialistaEntraNoDesempate(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, nil, []model.Interface{{Device: "SW-01", Name: "ether1", Mode: model.ModeAccess, NativeVLAN: ptr[uint16](100)}})
	ln := obs(model.OriginLibreNMS, t1, nil, []model.Interface{{Device: "SW-01", Name: "ether1", Mode: model.ModeTagged, TaggedVLANs: []uint16{200, 300}}})

	v := Merge(nd, ln)

	i := findIf(t, v, "SW-01", "ether1")
	assert.Equal(t, model.ModeAccess, i.Mode)
	assert.Empty(t, i.TaggedVLANs, "access sem tagged, coerente com o modo")
	d := findDiv(v, "interface", "SW-01|ether1", "tagged_vlans")
	require.NotNil(t, d, "a discordância aparece")
	assert.Equal(t, noVLANs, d.Chosen.Value)
}

func TestMergeMesmoNomeNaMesmaFonteSaoDevicesDiferentes(t *testing.T) {
	ln := obs(model.OriginLibreNMS, t0, []model.Device{
		{Name: "MikroTik", MgmtIP: netip.MustParseAddr("192.0.2.10")},
		{Name: "MikroTik", MgmtIP: netip.MustParseAddr("192.0.2.11")},
	}, nil)
	nd := obs(model.OriginNetdisco, t1, []model.Device{{Name: "mikrotik", MgmtIP: netip.MustParseAddr("192.0.2.11"), Serial: "X"}}, nil)

	v := Merge(ln, nd)

	require.Len(t, v.Devices, 2, "dois routers com a identidade padrão")
	assert.Empty(t, findDiv(v, "device", "MIKROTIK", "mgmt_ip"), "nenhum IP misturado")
}

func TestMergeMesmoIPComPrefixosDiferentes(t *testing.T) {
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		IPs: []model.IPAddr{{Device: "SW-01", Interface: "Vlanif10", Address: netip.MustParsePrefix("192.0.2.1/32")}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		IPs: []model.IPAddr{{Device: "SW-01", Interface: "Vlanif10", Address: netip.MustParsePrefix("192.0.2.1/24")}}}

	v := Merge(nd, ln)

	require.Len(t, v.IPs, 1)
	assert.Equal(t, "192.0.2.1/24", v.IPs[0].Address.String(), "o mais recente")
	require.NotNil(t, findDiv(v, "ip", "SW-01|192.0.2.1", "prefix"))
}

func TestR9_EnlacePerdedorCaiTambemPelaOutraPonta(t *testing.T) {
	a1 := model.IfRef{Device: "SW-A", Interface: "p1"}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Links: []model.Link{{A: a1, B: model.IfRef{Device: "SW-B", Interface: "p2"}}}}
	c3 := model.IfRef{Device: "SW-C", Interface: "p3"}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		Links: []model.Link{{A: a1, B: c3}, {A: c3, B: a1}}}

	v := Merge(nd, ln)

	require.Len(t, v.Links, 1, "só o vizinho escolhido fica")
	assert.Equal(t, "SW-B", v.Links[0].B.Device)
	require.NotNil(t, findDiv(v, "link", "SW-A|p1", "neighbor"))
}

func TestMergeNomesRepetidosGanhamIPEInterfacesNaoSeMisturam(t *testing.T) {
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t0,
		Devices: []model.Device{
			{Name: "MikroTik@192-0-2-10", MgmtIP: netip.MustParseAddr("192.0.2.10")},
			{Name: "MikroTik@192-0-2-11", MgmtIP: netip.MustParseAddr("192.0.2.11")},
		},
		Interfaces: []model.Interface{{Device: "MikroTik@192-0-2-10", Name: "ether1"}, {Device: "MikroTik@192-0-2-11", Name: "ether2"}}}
	nd := obs(model.OriginNetdisco, t1, []model.Device{{Name: "MikroTik", MgmtIP: netip.MustParseAddr("192.0.2.11")}}, nil)

	v := Merge(ln, nd)

	require.Len(t, v.Devices, 2)
	assert.Equal(t, "MIKROTIK@192-0-2-10", v.Devices[0].Name)
	assert.Equal(t, "MIKROTIK@192-0-2-11", v.Devices[1].Name)
	assert.Empty(t, v.Divergences, "o sufixo de uma fonte não é divergência de nome")
	findIf(t, v, "MIKROTIK@192-0-2-10", "ether1")
	findIf(t, v, "MIKROTIK@192-0-2-11", "ether2")
}

func TestR9_IDsDiferentesDoMesmoDeviceSaoDivergencia(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.5")
	a := obs(model.OriginLibreNMS, t0, []model.Device{{Name: "SW-05", MgmtIP: ip, IDs: model.ExternalIDs{LibreNMS: 12}}}, nil)
	b := obs(model.OriginLibreNMS, t1, []model.Device{{Name: "sw-05", MgmtIP: ip, IDs: model.ExternalIDs{LibreNMS: 57}}}, nil)

	v := Merge(a, b)

	require.Len(t, v.Devices, 1)
	require.NotNil(t, findDiv(v, "device", "SW-05", "librenms_id"))
}

func TestR9_FontesDoMesmoCicloDesempatamPelaOrdemNaoPeloRelogio(t *testing.T) {
	mk := func(ndAt, lnAt time.Time) *model.View {
		return Merge(
			obs(model.OriginNetdisco, ndAt, []model.Device{{Name: "SW-01", Site: "A"}}, nil),
			obs(model.OriginLibreNMS, lnAt, []model.Device{{Name: "SW-01", Site: "B"}}, nil))
	}
	x := mk(t0, t0.Add(200*time.Millisecond))
	y := mk(t0.Add(300*time.Millisecond), t0)
	assert.Equal(t, x.Devices[0].Site, y.Devices[0].Site, "lidas em paralelo, sem sorteio")
	assert.Equal(t, "ordem das fontes", findDiv(x, "device", "SW-01", "site").Reason)
}

func TestMergeInterfaceSemDeviceNaoDerruba(t *testing.T) {
	o := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Interfaces: []model.Interface{{Device: " ", Name: "ether1"}},
		IPs:        []model.IPAddr{{Device: "", Address: netip.MustParsePrefix("192.0.2.1/24")}}}
	assert.NotPanics(t, func() { Merge(o) })
}

func TestMergeNoSemIPNaoJuntaDevicesDeIPsDiferentes(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{
		{Name: "MikroTik@192-0-2-10", MgmtIP: netip.MustParseAddr("192.0.2.10")},
		{Name: "MikroTik@192-0-2-11", MgmtIP: netip.MustParseAddr("192.0.2.11")},
	}, nil)
	ln := obs(model.OriginLibreNMS, t1, []model.Device{{Name: "MikroTik"}}, nil)

	v := Merge(nd, ln)

	assert.Len(t, v.Devices, 2, "o nó sem IP junta com no máximo um dos dois")
	names := map[string]bool{}
	for _, d := range v.Devices {
		assert.False(t, names[d.Name], "nomes finais únicos")
		names[d.Name] = true
	}
}

func TestMergeNomesRepetidosSemIPSaoNumerados(t *testing.T) {
	a := obs(model.OriginNetdisco, t0, []model.Device{{Name: "SW"}, {Name: "SW"}}, nil)
	v := Merge(a)
	require.Len(t, v.Devices, 2)
	assert.ElementsMatch(t, []string{"SW", "SW@N2"}, []string{v.Devices[0].Name, v.Devices[1].Name})
}

func TestMergeVizinhoCitadoPorIP(t *testing.T) {
	sw5 := model.Device{Name: "SW5", MgmtIP: netip.MustParseAddr("192.0.2.5"), Platform: model.PlatformHuaweiVRP}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links: []model.Link{{A: model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}, B: model.IfRef{Device: "192.0.2.5", Interface: "GE0/0/9"}}}}
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1, Devices: []model.Device{sw5},
		Links: []model.Link{{A: model.IfRef{Device: "SW5", Interface: "GigabitEthernet0/0/9"}, B: model.IfRef{Device: "SW-01", Interface: "GigabitEthernet0/0/1"}}}}

	v := Merge(nd, ln)

	require.Len(t, v.Links, 1, "as duas pontas do mesmo enlace")
	assert.True(t, v.Links[0].BothSides)
	assert.Equal(t, "SW5", v.Links[0].B.Device)
}

func TestMergeVizinhoComNomeAmbiguoNaoEAtribuidoAoAcaso(t *testing.T) {
	ln := obs(model.OriginLibreNMS, t0, []model.Device{{Name: "MikroTik", MgmtIP: netip.MustParseAddr("192.0.2.10")}}, nil)
	nd := &model.Observation{Source: model.OriginNetdisco, At: t1,
		Devices: []model.Device{
			{Name: "MikroTik@192-0-2-10", MgmtIP: netip.MustParseAddr("192.0.2.10")},
			{Name: "MikroTik@192-0-2-11", MgmtIP: netip.MustParseAddr("192.0.2.11")},
			swDevice("SW-01", "192.0.2.1"),
		},
		Links: []model.Link{{A: model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}, B: model.IfRef{Device: "MikroTik", Interface: "ether1"}}}}

	v := Merge(ln, nd)

	require.Len(t, v.Links, 1)
	ends := []string{v.Links[0].A.Device, v.Links[0].B.Device}
	assert.ElementsMatch(t, []string{"MIKROTIK", "SW-01"}, ends, "fica o nome citado, sem escolher um dos dois")
	for _, d := range v.Devices {
		assert.NotEqual(t, "MIKROTIK", d.Name)
	}
}

func TestMergeFalhaUsaONomeDaVisao(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{swDevice("SW-CORE", "192.0.2.9")}, nil)
	ln := &model.Observation{Source: model.OriginLibreNMS, At: t1,
		Devices:  []model.Device{swDevice("sw-core.inet", "192.0.2.9")},
		Failures: []model.Failure{{Device: "sw-core.inet", Error: "timeout"}}}

	v := Merge(nd, ln)

	assert.Equal(t, []model.Failure{{Device: "SW-CORE", Error: "timeout"}}, v.Failures)
}

func TestIdentidadeEOIPDeGerencia(t *testing.T) {
	// Mesmo nome, IPs diferentes: devices diferentes (decisão de 2026-11-11).
	ln := obs(model.OriginLibreNMS, t0, []model.Device{{Name: "sw-core", MgmtIP: netip.MustParseAddr("192.0.2.1")}}, nil)
	nd := obs(model.OriginNetdisco, t1, []model.Device{{Name: "SW-CORE", MgmtIP: netip.MustParseAddr("192.0.2.101")}}, nil)
	v := Merge(ln, nd)
	require.Len(t, v.Devices, 2)
	assert.ElementsMatch(t, []string{"SW-CORE@192-0-2-1", "SW-CORE@192-0-2-101"}, []string{v.Devices[0].Name, v.Devices[1].Name})

	// Mesmo IP, nomes diferentes: o mesmo device, com divergência de nome.
	a := obs(model.OriginLibreNMS, t0, []model.Device{{Name: "sw-core", MgmtIP: netip.MustParseAddr("192.0.2.1")}}, nil)
	b := obs(model.OriginNetdisco, t1, []model.Device{{Name: "SW-NUCLEO", MgmtIP: netip.MustParseAddr("192.0.2.1")}}, nil)
	v = Merge(a, b)
	require.Len(t, v.Devices, 1)
	require.NotNil(t, findDiv(v, "device", v.Devices[0].Name, "name"))
}

func TestNameKeySoTiraOSufixoGerado(t *testing.T) {
	assert.Equal(t, "MIKROTIK", nameKey("MikroTik@192-0-2-10"))
	assert.Equal(t, "SW", nameKey("sw@n2.exemplo.net"))
	assert.Equal(t, "OLT#1", nameKey("OLT#1"), "# do nome real fica")
	assert.Equal(t, "CPE@CLIENTE", nameKey("cpe@cliente"), "@ do nome real fica")
}

func TestR9_MACDoDeviceComOrigem(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{{Name: "SW-01", MAC: "02:00:00:00:00:14"}}, nil)
	ln := obs(model.OriginLibreNMS, t1, []model.Device{{Name: "SW-01", Vendor: "huawei"}}, nil)

	v := Merge(nd, ln)

	assert.Empty(t, v.Divergences, "só uma fonte informa o MAC: não é divergência")
	require.Len(t, v.Devices, 1)
	assert.Equal(t, "02:00:00:00:00:14", v.Devices[0].MAC)
	assert.Equal(t, model.OriginNetdisco, v.Devices[0].FieldOrigins["mac"])
}

func TestR9_MACEmFormatosDiferentesNaoDiverge(t *testing.T) {
	nd := obs(model.OriginNetdisco, t0, []model.Device{{Name: "SW-01", MAC: "02:00:00:00:00:14"}}, nil)
	ln := obs(model.OriginLibreNMS, t1, []model.Device{{Name: "SW-01", MAC: "0200.0000.0014"}}, nil)
	assert.Empty(t, Merge(nd, ln).Divergences, "o mesmo MAC escrito de outro jeito")

	ln = obs(model.OriginLibreNMS, t1, []model.Device{{Name: "SW-01", MAC: "02:00:00:00:00:99"}}, nil)
	assert.NotEmpty(t, Merge(nd, ln).Divergences, "MACs diferentes: divergência, nunca escolha silenciosa")
}

func olt(name, ip, mac string) model.Device {
	return model.Device{Name: name, Platform: model.PlatformZTEZXAN, MgmtIP: netip.MustParseAddr(ip), MAC: mac}
}

func TestR9_VizinhoResolvidoPeloMACDoChassi(t *testing.T) {
	// A OLT anuncia o sysName padrão ("ZXAN"): só o MAC do chassi a identifica.
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1"), olt("OLT-01", "192.0.2.3", "02:00:00:00:00:33")},
		Links: []model.Link{{A: model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}, B: model.IfRef{Device: "ZXAN", Interface: "xgei_1/20/1"},
			RemoteIDs: []string{"02-00-00-00-00-33"}}}}

	v := Merge(nd)

	require.Len(t, v.Links, 1)
	ends := []string{v.Links[0].A.Device, v.Links[0].B.Device}
	assert.ElementsMatch(t, []string{"SW-01", "OLT-01"}, ends)
	assert.Empty(t, v.Links[0].RemoteIDs, "vizinho resolvido não carrega os identificadores")
}

func TestR9_VizinhoResolvidoPorIPDeInterface(t *testing.T) {
	// O LLDP anuncia o IP do uplink da OLT, não o de gerência.
	ln := obs(model.OriginLibreNMS, t0, []model.Device{olt("OLT-01", "192.0.2.3", "")}, nil)
	ln.IPs = []model.IPAddr{{Device: "OLT-01", Interface: "vlan100", Address: netip.MustParsePrefix("10.0.100.3/24")}}
	nd := &model.Observation{Source: model.OriginNetdisco, At: t1, Devices: []model.Device{swDevice("SW-01", "192.0.2.1")},
		Links: []model.Link{{A: model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}, B: model.IfRef{Device: "10.0.100.3", Interface: "xgei_1/20/1"},
			RemoteIDs: []string{"10.0.100.3"}}}}

	v := Merge(ln, nd)

	require.Len(t, v.Links, 1)
	assert.ElementsMatch(t, []string{"SW-01", "OLT-01"}, []string{v.Links[0].A.Device, v.Links[0].B.Device})
}

func TestR9_IPOuMACCompartilhadoNaoResolve(t *testing.T) {
	// Dois devices com o mesmo MAC de interface e o mesmo IP de interface
	// (VRRP, por exemplo): nenhum dos dois é escolhido.
	nd := &model.Observation{Source: model.OriginNetdisco, At: t0,
		Devices: []model.Device{swDevice("SW-01", "192.0.2.1"), swDevice("RB-A", "192.0.2.10"), swDevice("RB-B", "192.0.2.11")},
		Interfaces: []model.Interface{
			{Device: "RB-A", Name: "vrrp1", MAC: "00:00:5e:00:01:01"},
			{Device: "RB-B", Name: "vrrp1", MAC: "00:00:5e:00:01:01"},
		},
		IPs: []model.IPAddr{
			{Device: "RB-A", Interface: "vrrp1", Address: netip.MustParsePrefix("10.0.0.1/24")},
			{Device: "RB-B", Interface: "vrrp1", Address: netip.MustParsePrefix("10.0.0.1/24")},
		},
		Links: []model.Link{{A: model.IfRef{Device: "SW-01", Interface: "GE0/0/1"}, B: model.IfRef{Device: "gw", Interface: "ether1"},
			RemoteIDs: []string{"10.0.0.1", "00:00:5e:00:01:01"}}}}

	v := Merge(nd)

	require.Len(t, v.Links, 1)
	l := v.Links[0]
	assert.ElementsMatch(t, []string{"SW-01", "GW"}, []string{l.A.Device, l.B.Device}, "fica o nome anunciado")
	assert.Equal(t, []string{"00:00:5e:00:01:01", "10.0.0.1"}, l.RemoteIDs, "identificadores guardados para a pendência")
}
