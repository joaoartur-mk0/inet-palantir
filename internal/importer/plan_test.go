package importer

import (
	"encoding/json"
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

func testRules(t *testing.T) *config.Import {
	t.Helper()
	r := &config.Import{
		OutputDir: t.TempDir(),
		Sites:     []config.SiteRule{{Site: "pop-centro", Name: "-CENTRO-"}, {Site: "pop-norte", Subnets: []string{"198.51.100.0/24"}}},
		Roles: []config.RoleRule{
			{Role: "rb", Platforms: []string{model.PlatformRouterOSv7}},
			{Role: "sw", Platforms: []string{model.PlatformHuaweiVRP, model.PlatformDatacomDmOS}},
			{Role: "olt", Platforms: []string{model.PlatformZTEZXAN}},
		},
	}
	require.NoError(t, r.Prepare())
	return r
}

func ptr[T any](v T) *T { return &v }

func catalog() model.Catalog {
	return model.Catalog{
		Sites:         []model.CatalogItem{{ID: 1, Slug: "pop-centro", Name: "POP-CENTRO"}, {ID: 2, Slug: "pop-norte", Name: "POP-NORTE"}},
		Roles:         []model.CatalogItem{{ID: 1, Slug: "rb", Name: "RB"}, {ID: 2, Slug: "sw", Name: "SW"}, {ID: 3, Slug: "olt", Name: "OLT"}},
		Manufacturers: []model.CatalogItem{{ID: 1, Slug: "mikrotik", Name: "MikroTik"}, {ID: 2, Slug: "huawei", Name: "Huawei"}},
		DeviceTypes:   []model.CatalogItem{{ID: 1, Slug: "huawei-s6720", Name: "S6720", Parent: "huawei"}},
		Platforms:     []model.CatalogItem{{ID: 1, Slug: model.PlatformRouterOSv7, Name: "RouterOS 7"}, {ID: 2, Slug: model.PlatformHuaweiVRP, Name: "VRP"}},
		Tags:          []model.CatalogItem{{ID: 1, Slug: model.TagImported, Name: "importado-v1"}, {ID: 2, Slug: model.TagInactivePort, Name: "porta-inativa"}, {ID: 3, Slug: "monitorar", Name: "monitorar"}},
	}
}

// changesOf devolve as mudanças de um objeto, por campo.
func changesOf(res *Result, kind, key string) map[string]model.Change {
	out := map[string]model.Change{}
	for _, c := range res.Plan.Changes {
		if c.Kind == kind && c.Key == key {
			out[c.Field] = c
		}
	}
	return out
}

func hasUnresolved(res *Result, kind, key string) bool {
	return slices.ContainsFunc(res.Unresolved, func(u Unresolved) bool { return u.Kind == kind && u.Key == key })
}

// newRB é um device novo, com interfaces, VLANs, IPs e um enlace para um
// switch que já existe no NetBox.
func scenario() (*model.View, *model.Intended) {
	view := &model.View{
		Devices: []model.Device{
			{Name: "RB-CENTRO-01", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.1"), Model: "CCR2004-16G-2S+",
				Serial: "SN1", Version: "7.12.1", IDs: model.ExternalIDs{LibreNMS: 10, NetdiscoIP: netip.MustParseAddr("192.0.2.1")},
				FieldOrigins: map[string]model.Origin{"serial": model.OriginLibreNMS}},
			// Já existe no NetBox com outro nome: casa pelo IP.
			{Name: "dev-06", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("198.51.100.1"), Model: "S6720",
				Serial: "SN3", Version: "V200R019C10SPC500", IDs: model.ExternalIDs{LibreNMS: 6}},
			// Sem regra de site.
			{Name: "DEV-99", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("203.0.113.9")},
		},
		Interfaces: []model.Interface{
			{Device: "RB-CENTRO-01", Name: "ether1", Type: "ethernetCsmacd", SpeedMbps: 1000, AdminUp: ptr(true), OperUp: ptr(true), MTU: 1500},
			{Device: "RB-CENTRO-01", Name: "sfp-sfpplus1", Type: "ethernetCsmacd", SpeedMbps: 10000, AdminUp: ptr(true), OperUp: ptr(false),
				Mode: model.ModeTagged, NativeVLAN: ptr(uint16(1)), TaggedVLANs: []uint16{100, 200}},
			{Device: "RB-CENTRO-01", Name: "vlan-100", Type: "l2vlan", Parent: "sfp-sfpplus1"},
			{Device: "dev-06", Name: "XGigabitEthernet0/0/1", Type: "ethernetCsmacd", AdminUp: ptr(false), OperUp: ptr(false),
				Mode: model.ModeTagged, TaggedVLANs: []uint16{100}, Description: "uplink"},
			{Device: "dev-06", Name: "XGigabitEthernet0/0/2", Type: "ethernetCsmacd", OperUp: ptr(true), Parent: "Eth-Trunk1"},
			{Device: "dev-06", Name: "Eth-Trunk1", Type: "ieee8023adLag"},
			{Device: "DEV-99", Name: "GigabitEthernet0/0/1"},
		},
		VLANs: []model.VLAN{{Device: "RB-CENTRO-01", ID: 200, Name: "clientes"}},
		IPs: []model.IPAddr{
			{Device: "RB-CENTRO-01", Interface: "ether1", Address: netip.MustParsePrefix("192.0.2.1/24")},
			{Device: "dev-06", Interface: "Vlanif1", Address: netip.MustParsePrefix("198.51.100.1/24")},
			{Device: "DEV-99", Interface: "GigabitEthernet0/0/1", Address: netip.MustParsePrefix("203.0.113.9/24")},
		},
		Links: []model.Link{
			{A: model.IfRef{Device: "RB-CENTRO-01", Interface: "sfp-sfpplus1"}, B: model.IfRef{Device: "dev-06", Interface: "XGigabitEthernet0/0/1"},
				Source: model.LinkLLDP, BothSides: true, Origins: []model.Origin{model.OriginNetdisco}},
			{A: model.IfRef{Device: "RB-CENTRO-01", Interface: "ether1"}, B: model.IfRef{Device: "dev-06", Interface: "XGigabitEthernet0/0/2"},
				Source: model.LinkLLDP, BothSides: false},
		},
		Divergences: []model.Divergence{
			{Kind: model.KindDevice, Key: "RB-CENTRO-01", Field: "serial", Chosen: model.Candidate{Origin: model.OriginLibreNMS, Value: "SN1"},
				Candidates: []model.Candidate{{Origin: model.OriginLibreNMS, Value: "SN1"}, {Origin: model.OriginNetdisco, Value: "sn1-x"}}, Reason: "especialista"},
			{Kind: model.KindDevice, Key: "dev-06", Field: "vendor", Chosen: model.Candidate{Origin: model.OriginNetdisco, Value: "huawei"},
				Candidates: []model.Candidate{{Origin: model.OriginNetdisco, Value: "huawei"}, {Origin: model.OriginLibreNMS, Value: "Huawei Tech"}}, Reason: "mais recente"},
		},
	}
	nb := &model.Intended{
		Devices: []model.Device{
			{Name: "SW-NORTE-01", Site: "POP-NORTE", Role: "SW", Platform: model.PlatformHuaweiVRP, Model: "S6720", Vendor: "Huawei",
				MgmtIP: netip.MustParseAddr("198.51.100.1"), Serial: "OLD", Tags: []string{"monitorar"}, IDs: model.ExternalIDs{NetBox: 7}},
			{Name: "OLT-ANTIGA", Site: "POP-NORTE", Role: "OLT", MgmtIP: netip.MustParseAddr("198.51.100.200"), IDs: model.ExternalIDs{NetBox: 8}},
		},
		Interfaces: []model.Interface{
			{Device: "SW-NORTE-01", Name: "XGigabitEthernet0/0/1", NetBoxID: 70, AdminUp: ptr(true), Mode: model.ModeTagged,
				TaggedVLANs: []uint16{100, 300}, Tags: []string{"uplink-critico"}, Description: "uplink"},
			{Device: "SW-NORTE-01", Name: "XGigabitEthernet0/0/2", NetBoxID: 71, Tags: []string{model.TagInactivePort}},
			{Device: "SW-NORTE-01", Name: "Eth-Trunk1", NetBoxID: 72},
			{Device: "SW-NORTE-01", Name: "Vlanif1", NetBoxID: 73},
			{Device: "SW-NORTE-01", Name: "GigabitEthernet0/0/48", NetBoxID: 74},
		},
		VLANs: []model.VLAN{{ID: 100, Name: "gerencia", NetBoxID: 100}, {ID: 300, Name: "velha", NetBoxID: 300}, {ID: 1, Name: "default", NetBoxID: 1, Scoped: true}},
		IPs: []model.IPAddr{
			{Device: "SW-NORTE-01", Interface: "Vlanif1", Address: netip.MustParsePrefix("198.51.100.1/25"), NetBoxID: 900},
		},
		Catalog: catalog(),
	}
	return view, nb
}

func TestBuildCriaDeviceNovoComTudo(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))

	dev := changesOf(res, model.KindDevice, "RB-CENTRO-01")
	assert.Equal(t, "pop-centro", dev[model.FieldSite].To)
	assert.Equal(t, "rb", dev[model.FieldRole].To)
	assert.Equal(t, "mikrotik-ccr2004-16g-2s-plus", dev[model.FieldDeviceType].To)
	assert.Equal(t, model.PlatformRouterOSv7, dev[model.FieldPlatform].To)
	assert.Equal(t, "SN1", dev[model.FieldSerial].To)
	assert.Equal(t, model.OriginLibreNMS, dev[model.FieldSerial].Origin)
	assert.Equal(t, "7.12.1", dev[model.FieldFirmware].To)
	assert.Equal(t, "10", dev[model.FieldLibreNMSID].To)
	assert.Equal(t, "192.0.2.1", dev[model.FieldNetdiscoIP].To)
	assert.Equal(t, model.TagImported, dev[model.FieldTags].To)
	assert.Equal(t, "192.0.2.1/24", dev[model.FieldPrimaryIP].To)
	assert.Equal(t, model.OpUpdate, dev[model.FieldPrimaryIP].Op) // depois de criar o IP
	assert.Zero(t, dev[model.FieldPrimaryIP].ObjectID)

	// Device type mínimo criado sob demanda; fabricante já existia.
	assert.Equal(t, "CCR2004-16G-2S+", changesOf(res, model.KindDeviceType, "mikrotik-ccr2004-16g-2s-plus")[model.FieldName].To)
	assert.Empty(t, changesOf(res, model.KindManufacturer, "mikrotik"))

	sfp := changesOf(res, model.KindInterface, "RB-CENTRO-01|sfp-sfpplus1")
	assert.Equal(t, if10GSFPP, sfp[model.FieldType].To)
	assert.Equal(t, "tagged", sfp[model.FieldMode].To)
	assert.Equal(t, "1", sfp[model.FieldUntaggedVLAN].To)
	assert.Equal(t, "100,200", sfp[model.FieldTaggedVLANs].To)
	assert.Equal(t, model.TagImported+","+model.TagInactivePort, sfp[model.FieldTags].To)
	assert.Equal(t, "10000", sfp[model.FieldSpeed].To)

	sub := changesOf(res, model.KindInterface, "RB-CENTRO-01|vlan-100")
	assert.Equal(t, "RB-CENTRO-01|sfp-sfpplus1", sub[model.FieldParent].To)
	assert.Equal(t, ifVirtual, sub[model.FieldType].To)

	// VLAN 200 não existe: criada global, com o nome observado. A 100 já
	// existe global. A 1 só existe num site: não serve a outros sites, e a
	// global é criada ao lado.
	v200 := changesOf(res, model.KindVLAN, "200")
	assert.Equal(t, "clientes", v200[model.FieldName].To)
	assert.Empty(t, changesOf(res, model.KindVLAN, "100"))
	assert.Equal(t, 100, res.Plan.Refs[model.RefKey(model.KindVLAN, "100")])
	assert.Equal(t, "VLAN0001", changesOf(res, model.KindVLAN, "1")[model.FieldName].To)
	assert.NotContains(t, res.Plan.Refs, model.RefKey(model.KindVLAN, "1"))

	ip := changesOf(res, model.KindIP, "192.0.2.1/24")
	assert.Equal(t, "RB-CENTRO-01|ether1", ip[model.FieldInterface].To)

	// Cabo só para o enlace visto pelos dois lados, com os nomes do NetBox.
	cab := changesOf(res, model.KindCable, "RB-CENTRO-01|sfp-sfpplus1~SW-NORTE-01|XGigabitEthernet0/0/1")
	assert.Equal(t, "lldp", cab[model.FieldLinkSource].To)
	n := 0
	for _, c := range res.Plan.Changes {
		if c.Kind == model.KindCable {
			n++
		}
	}
	assert.Equal(t, 4, n) // a, b, link_source, tags de um cabo só
}

func TestBuildDeviceSemRegraNaoECriado(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))
	assert.True(t, hasUnresolved(res, UnresolvedNoSite, "DEV-99"))
	assert.Empty(t, changesOf(res, model.KindDevice, "DEV-99"))
	assert.Empty(t, changesOf(res, model.KindInterface, "DEV-99|GigabitEthernet0/0/1"))
	assert.Empty(t, changesOf(res, model.KindIP, "203.0.113.9/24"))
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Sheet == SheetUnresolved && r.Object == "DEV-99" }))
}

func TestR5_CamposProtegidosNaoMudam(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))
	for _, c := range res.Plan.Changes {
		if c.Op == model.OpUpdate {
			assert.False(t, model.IsProtected(c.Field), "campo protegido mudou: %+v", c)
		}
	}
	// O device existente mantém o nome do NetBox: tudo é planejado com ele.
	dev := changesOf(res, model.KindDevice, "SW-NORTE-01")
	assert.NotContains(t, dev, model.FieldName)
	assert.Equal(t, "SN3", dev[model.FieldSerial].To)
	assert.Equal(t, "OLD", dev[model.FieldSerial].From)
	assert.Equal(t, 7, dev[model.FieldSerial].ObjectID)
	assert.Empty(t, changesOf(res, model.KindDevice, "dev-06"))
	// Tags da interface: só porta-inativa muda; as atuais vão no plano.
	assert.Equal(t, []string{"uplink-critico"}, res.Plan.IfTags["SW-NORTE-01|XGigabitEthernet0/0/1"])
}

func TestBuildAtualizaPortaExistente(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))

	up := changesOf(res, model.KindInterface, "SW-NORTE-01|XGigabitEthernet0/0/1")
	assert.Equal(t, "false", up[model.FieldEnabled].To)
	// VLAN 300 sumiu da porta: sai da porta; o objeto VLAN fica (R4).
	assert.Equal(t, "100,300", up[model.FieldTaggedVLANs].From)
	assert.Equal(t, "100", up[model.FieldTaggedVLANs].To)
	assert.Equal(t, "true", up[model.FieldInactive].To)
	assert.NotContains(t, up, model.FieldDescription) // igual
	assert.Equal(t, 70, up[model.FieldEnabled].ObjectID)

	// Porta voltou a operar: porta-inativa sai; membro do LAG.
	p2 := changesOf(res, model.KindInterface, "SW-NORTE-01|XGigabitEthernet0/0/2")
	assert.Equal(t, "false", p2[model.FieldInactive].To)
	assert.Equal(t, "SW-NORTE-01|Eth-Trunk1", p2[model.FieldLAG].To)

	// IP existente com outra máscara: o observado vence.
	ip := changesOf(res, model.KindIP, "198.51.100.1/24")
	assert.Equal(t, "198.51.100.1/25", ip[model.FieldAddress].From)
	assert.NotContains(t, ip, model.FieldInterface)
	// Primário: o NetBox já tem 198.51.100.1 como gerência.
	assert.NotContains(t, changesOf(res, model.KindDevice, "SW-NORTE-01"), model.FieldPrimaryIP)
}

func TestR4_ImportNuncaApaga(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))
	for _, c := range res.Plan.Changes {
		assert.Contains(t, []model.Op{model.OpCreate, model.OpUpdate}, c.Op)
	}
	assert.Empty(t, changesOf(res, model.KindDevice, "OLT-ANTIGA"))
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Object == "OLT-ANTIGA" && r.Action == ActionNotObserved }))
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool {
		return r.Object == "SW-NORTE-01|GigabitEthernet0/0/48" && r.Action == ActionNotObserved
	}))
	assert.Empty(t, changesOf(res, model.KindInterface, "SW-NORTE-01|GigabitEthernet0/0/48"))
}

func TestR9_TodaResolucaoVaiParaPlanilha(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))
	// Divergência que virou mudança: valores das fontes na linha.
	i := slices.IndexFunc(res.Rows, func(r Row) bool { return r.Object == "RB-CENTRO-01" && r.Field == model.FieldSerial })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "SN1", res.Rows[i].LibreNMS)
	assert.Equal(t, "sn1-x", res.Rows[i].Netdisco)
	assert.Contains(t, res.Rows[i].Reason, "especialista")
	// Divergência que o NetBox não guarda (vendor) aparece mesmo assim.
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Object == "dev-06" && r.Field == "vendor" }))
	// Toda mudança tem linha.
	for _, c := range res.Plan.Changes {
		if c.Kind == model.KindTag || c.Kind == model.KindDeviceType || c.Kind == model.KindManufacturer || c.Kind == model.KindPlatform {
			continue
		}
		assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Object == c.Key && r.Field == c.Field }), "%+v", c)
	}
}

func TestR3_ImportDuasVezesNaoMudaNada(t *testing.T) {
	// NetBox já igual ao observado: plano vazio.
	view := &model.View{
		Devices: []model.Device{{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.2"),
			Model: "S6720", Serial: "SN", Version: "V1", IDs: model.ExternalIDs{LibreNMS: 3}}},
		Interfaces: []model.Interface{{Device: "SW-CENTRO-01", Name: "XGigabitEthernet0/0/1", AdminUp: ptr(true), OperUp: ptr(true),
			Mode: model.ModeAccess, NativeVLAN: ptr(uint16(100)), MTU: 9000, SpeedMbps: 10000, Description: "x"},
			{Device: "SW-CENTRO-01", Name: "Vlanif100"}},
		IPs: []model.IPAddr{{Device: "SW-CENTRO-01", Interface: "Vlanif100", Address: netip.MustParsePrefix("192.0.2.2/24")}},
	}
	nb := &model.Intended{
		Devices: []model.Device{{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.2"),
			Model: "S6720", Serial: "SN", Version: "V1", IDs: model.ExternalIDs{NetBox: 1, LibreNMS: 3}}},
		Interfaces: []model.Interface{{Device: "SW-CENTRO-01", Name: "XGigabitEthernet0/0/1", NetBoxID: 1, AdminUp: ptr(true),
			Mode: model.ModeAccess, NativeVLAN: ptr(uint16(100)), MTU: 9000, SpeedMbps: 10000, Description: "x"},
			{Device: "SW-CENTRO-01", Name: "Vlanif100", NetBoxID: 2}},
		VLANs:   []model.VLAN{{ID: 100, Name: "gerencia", NetBoxID: 5}},
		IPs:     []model.IPAddr{{Device: "SW-CENTRO-01", Interface: "Vlanif100", Address: netip.MustParsePrefix("192.0.2.2/24"), NetBoxID: 9}},
		Catalog: catalog(),
	}
	res := Build(view, nb, testRules(t))
	assert.Empty(t, res.Plan.Changes)
	assert.Empty(t, res.Unresolved)

	// E o mesmo plano duas vezes com os mesmos dados.
	v2, nb2 := scenario()
	a, b := Build(v2, nb2, testRules(t)), Build(v2, nb2, testRules(t))
	assert.Equal(t, a, b)
}

func TestBuildCaboDivergenteNaoApaga(t *testing.T) {
	view, nb := scenario()
	nb.Links = []model.Link{{A: model.IfRef{Device: "SW-NORTE-01", Interface: "XGigabitEthernet0/0/1"},
		B: model.IfRef{Device: "OLT-ANTIGA", Interface: "xgei_1/1/1"}, NetBoxID: 5}}
	res := Build(view, nb, testRules(t))
	assert.True(t, hasUnresolved(res, UnresolvedCableConflict, "RB-CENTRO-01|sfp-sfpplus1~SW-NORTE-01|XGigabitEthernet0/0/1"))
	for _, c := range res.Plan.Changes {
		assert.NotEqual(t, model.KindCable, c.Kind)
	}
}

func TestBuildCasosDeIdentidade(t *testing.T) {
	rules := testRules(t)
	nb := &model.Intended{Devices: []model.Device{
		{Name: "SW-CENTRO-01", MgmtIP: netip.MustParseAddr("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 1}},
		{Name: "SW-CENTRO-03", IDs: model.ExternalIDs{NetBox: 3}}, // sem IP: casa pelo nome
	}, Catalog: catalog()}
	view := &model.View{Devices: []model.Device{
		// Mesmo nome, outro IP: device diferente, criado com sufixo.
		{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.99")},
		{Name: "sw-centro-03.inet", Platform: model.PlatformHuaweiVRP, Serial: "S3"},
		// Dois da visão casando com o mesmo do NetBox.
		{Name: "SW-CENTRO-03", Platform: model.PlatformHuaweiVRP},
		// IP de gerência sem interface.
		{Name: "RB-CENTRO-09", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.9")},
		// Site inexistente e role sem regra.
		{Name: "X-CENTRO-01", Platform: "desconhecida"},
	}}
	rules.Sites = append([]config.SiteRule{{Site: "pop-fantasma", Name: "^X-"}}, rules.Sites...)
	require.NoError(t, rules.Prepare())
	res := Build(view, nb, rules)

	suffixed := normalize.WithIPSuffix("SW-CENTRO-01", "192.0.2.99")
	assert.Equal(t, suffixed, changesOf(res, model.KindDevice, suffixed)[model.FieldName].To)
	assert.Empty(t, changesOf(res, model.KindDevice, "SW-CENTRO-01"))
	assert.Equal(t, "S3", changesOf(res, model.KindDevice, "SW-CENTRO-03")[model.FieldSerial].To)
	assert.True(t, hasUnresolved(res, UnresolvedDuplicate, "SW-CENTRO-03"))
	// IP de gerência sem interface: vai para a interface mgmt, como primário.
	assert.False(t, hasUnresolved(res, UnresolvedMgmtIP, "RB-CENTRO-09"))
	assert.Equal(t, "192.0.2.9/32", changesOf(res, model.KindDevice, "RB-CENTRO-09")[model.FieldPrimaryIP].To)
	assert.Equal(t, "RB-CENTRO-09|mgmt", changesOf(res, model.KindIP, "192.0.2.9/32")[model.FieldInterface].To)
	assert.True(t, hasUnresolved(res, UnresolvedUnknownSite, "X-CENTRO-01"))
	assert.True(t, hasUnresolved(res, UnresolvedNoRole, "X-CENTRO-01"))
	// Fabricante desconhecido e modelo ausente: cadastro base mínimo.
	assert.NotEmpty(t, changesOf(res, model.KindDeviceType, "huawei-generico"))
}

func TestUsableModel(t *testing.T) {
	assert.True(t, usableModel("S6720-50L-HI-48S"))
	assert.False(t, usableModel(""))
	assert.False(t, usableModel("enterprises.3902.1082.1001.320.2.1"))
	assert.False(t, usableModel(".1.3.6.1.4.1.2011"))
	assert.False(t, usableModel("3902.1082"))
}

// TestBuildFixtures roda o planejador sobre a visão mesclada dos fixtures
// do Netdisco e do LibreNMS contra o NetBox capturado (arquivo-ouro).
func TestBuildFixtures(t *testing.T) {
	var obs []*model.Observation
	for _, f := range []string{"netdisco", "librenms"} {
		var o model.Observation
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", f, "observation.golden.json"))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &o))
		obs = append(obs, &o)
	}
	view := normalize.Merge(obs...)
	var nb model.Intended
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "netbox", "intended.golden.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &nb))
	nb.Catalog = catalog()

	res := Build(view, &nb, testRules(t))
	got, err := json.MarshalIndent(res, "", "  ")
	require.NoError(t, err)
	golden := filepath.Join("testdata", "plan.golden.json")
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o750))
		require.NoError(t, os.WriteFile(golden, append(got, '\n'), 0o600))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
}

func TestWriteCSV(t *testing.T) {
	view, nb := scenario()
	res := Build(view, nb, testRules(t))
	res.Rows = append(res.Rows, Row{Sheet: SheetDevices, Object: "X", Field: "description", Chosen: "=HYPERLINK(1)", Action: ActionUpdate})
	dir := t.TempDir()
	files, err := WriteCSV(dir, res)
	require.NoError(t, err)
	require.Len(t, files, len(Sheets))

	again := t.TempDir()
	_, err = WriteCSV(again, res)
	require.NoError(t, err)
	for _, s := range Sheets {
		a, err := os.ReadFile(filepath.Join(dir, s+".csv"))
		require.NoError(t, err)
		b, err := os.ReadFile(filepath.Join(again, s+".csv"))
		require.NoError(t, err)
		assert.Equal(t, a, b, s) // mesmos dados, mesmos arquivos
		assert.True(t, strings.HasPrefix(string(a), "objeto,campo,netbox,netdisco,librenms,escolhido,regra,acao\n"), s)
	}
	dev, err := os.ReadFile(filepath.Join(dir, "devices.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(dev), "'=HYPERLINK(1)")
	assert.NotContains(t, string(dev), ",=HYPERLINK")
	un, err := os.ReadFile(filepath.Join(dir, "nao_resolvidos.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(un), "DEV-99")

	_, err = WriteCSV(filepath.Join(dir, "devices.csv", "sub"), res)
	require.Error(t, err)
}

func TestTrunc(t *testing.T) {
	assert.Equal(t, "abc", trunc("abc", 5))
	assert.Equal(t, "ãé", trunc("ãéí", 2), "corta por caractere, não por byte")
}

func TestBuildPlatformDeOutroFabricanteTrocaODeviceType(t *testing.T) {
	nb := &model.Intended{Devices: []model.Device{{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, Vendor: "Huawei",
		Model: "S6720", MgmtIP: netip.MustParseAddr("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 2}}}, Catalog: catalog()}
	view := &model.View{Devices: []model.Device{{Name: "dev-02", Platform: model.PlatformZTEZXAN, MgmtIP: netip.MustParseAddr("192.0.2.2")}}}
	res := Build(view, nb, testRules(t))
	dev := changesOf(res, model.KindDevice, "SW-CENTRO-01")
	assert.Equal(t, model.PlatformZTEZXAN, dev[model.FieldPlatform].To)
	assert.Equal(t, "zte-generico", dev[model.FieldDeviceType].To)
	assert.NotEmpty(t, changesOf(res, model.KindManufacturer, "zte"))

	// Mesmo fabricante: platform muda, tipo fica.
	view.Devices[0].Platform = model.PlatformHuaweiVRP
	nb.Devices[0].Platform = ""
	res = Build(view, nb, testRules(t))
	assert.NotContains(t, changesOf(res, model.KindDevice, "SW-CENTRO-01"), model.FieldDeviceType)
}

func TestBuildCasosDaRevisao(t *testing.T) {
	rules := testRules(t)
	suffixed := normalize.WithIPSuffix("SW-CENTRO-01", "192.0.2.99")
	nb := &model.Intended{Devices: []model.Device{
		{Name: "SW-CENTRO-01", MgmtIP: netip.MustParseAddr("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 1}},
		// Criado numa importação anterior, ainda sem IP primário.
		{Name: suffixed, IDs: model.ExternalIDs{NetBox: 2}},
	}, Interfaces: []model.Interface{
		{Device: "SW-CENTRO-01", Name: "bond1", NetBoxID: 10, Type: "other"},
	}, Catalog: catalog()}
	view := &model.View{
		Devices: []model.Device{
			{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.99"), Serial: "S99"},
			{Name: "RB-CENTRO-05", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.5")},
			{Name: "sw-centro-01-b", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.2")},
		},
		Interfaces: []model.Interface{
			// Porta física com uma VLAN filha (sem tipo IF-MIB): não é LAG.
			{Device: "RB-CENTRO-05", Name: "ether2"},
			{Device: "RB-CENTRO-05", Name: "vlan100", Parent: "ether2"},
			// LAG cadastrado com outro tipo: vira lag; a membro aponta para ele.
			{Device: "sw-centro-01-b", Name: "bond1"},
			{Device: "sw-centro-01-b", Name: "ether2", Parent: "bond1", Type: "ethernetCsmacd"},
			// Pilha invertida: porta física "filha" de uma VLAN. Sem relação.
			{Device: "sw-centro-01-b", Name: "vlan100"},
			{Device: "sw-centro-01-b", Name: "ether3", Parent: "vlan100", Type: "ethernetCsmacd"},
		},
		// IP de gerência numa interface não observada: o primário não é
		// agendado, e o resto do device segue.
		IPs: []model.IPAddr{{Device: "RB-CENTRO-05", Interface: "lo", Address: netip.MustParsePrefix("192.0.2.5/32")}},
	}
	res := Build(view, nb, rules)

	dev := changesOf(res, model.KindDevice, suffixed)
	assert.Equal(t, "S99", dev[model.FieldSerial].To, "device com sufixo reencontrado (R3)")
	assert.Equal(t, model.OpUpdate, dev[model.FieldSerial].Op)

	assert.Equal(t, ifVirtual, changesOf(res, model.KindInterface, "RB-CENTRO-05|vlan100")[model.FieldType].To)
	e2 := changesOf(res, model.KindInterface, "RB-CENTRO-05|ether2")
	assert.NotEqual(t, ifLAG, e2[model.FieldType].To)
	assert.Equal(t, "RB-CENTRO-05|ether2", changesOf(res, model.KindInterface, "RB-CENTRO-05|vlan100")[model.FieldParent].To)

	lag := changesOf(res, model.KindInterface, "SW-CENTRO-01|bond1")
	assert.Equal(t, ifLAG, lag[model.FieldType].To)
	assert.Equal(t, "other", lag[model.FieldType].From)
	assert.Equal(t, "SW-CENTRO-01|bond1", changesOf(res, model.KindInterface, "SW-CENTRO-01|ether2")[model.FieldLAG].To)
	e3 := changesOf(res, model.KindInterface, "SW-CENTRO-01|ether3")
	assert.NotContains(t, e3, model.FieldLAG)
	assert.NotContains(t, e3, model.FieldParent)
	assert.NotEqual(t, ifLAG, changesOf(res, model.KindInterface, "SW-CENTRO-01|vlan100")[model.FieldType].To)

	assert.True(t, hasUnresolved(res, UnresolvedIPInterface, "192.0.2.5/32"))
	assert.True(t, hasUnresolved(res, UnresolvedMgmtIP, "RB-CENTRO-05"))
	assert.NotContains(t, changesOf(res, model.KindDevice, "RB-CENTRO-05"), model.FieldPrimaryIP)
	assert.NotEmpty(t, changesOf(res, model.KindDevice, "RB-CENTRO-05"))

	// Parcial: o que o NetBox tem fora do escopo não é "não observado".
	part := BuildPartial(&model.View{}, nb, rules)
	assert.False(t, slices.ContainsFunc(part.Rows, func(r Row) bool { return r.Action == ActionNotObserved }))
	full := Build(&model.View{}, nb, rules)
	assert.True(t, slices.ContainsFunc(full.Rows, func(r Row) bool { return r.Action == ActionNotObserved }))
}

func TestBuildCabosEIPsQueONetBoxRecusaria(t *testing.T) {
	nb := &model.Intended{
		Devices: []model.Device{
			{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 1}},
			{Name: "SW-CENTRO-02", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.3"), IDs: model.ExternalIDs{NetBox: 2}},
		},
		Interfaces: []model.Interface{
			{Device: "SW-CENTRO-01", Name: "XGigabitEthernet0/0/1", NetBoxID: 11, Type: "10gbase-x-sfpp", Cabled: true}, // cabo para patch panel
			{Device: "SW-CENTRO-02", Name: "XGigabitEthernet0/0/1", NetBoxID: 21, Type: "10gbase-x-sfpp"},
			{Device: "SW-CENTRO-01", Name: "Eth-Trunk1", NetBoxID: 12, Type: "lag"},
			{Device: "SW-CENTRO-02", Name: "Eth-Trunk1", NetBoxID: 22, Type: "lag"},
			{Device: "SW-CENTRO-01", Name: "Vlanif10", NetBoxID: 13, Type: "virtual"},
		},
		UnassignedIPs: []model.IPAddr{{Address: netip.MustParsePrefix("192.0.2.200/24"), NetBoxID: 9, AssignedTo: "ipam.fhrpgroup"}},
		Catalog:       catalog(),
	}
	view := &model.View{
		Devices: []model.Device{
			{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.2")},
			{Name: "SW-CENTRO-02", Platform: model.PlatformHuaweiVRP, MgmtIP: netip.MustParseAddr("192.0.2.3")},
		},
		Interfaces: []model.Interface{
			{Device: "SW-CENTRO-01", Name: "XGigabitEthernet0/0/1"}, {Device: "SW-CENTRO-02", Name: "XGigabitEthernet0/0/1"},
			{Device: "SW-CENTRO-01", Name: "Eth-Trunk1"}, {Device: "SW-CENTRO-02", Name: "Eth-Trunk1"},
			{Device: "SW-CENTRO-01", Name: "Vlanif10"},
		},
		Links: []model.Link{
			{A: model.IfRef{Device: "SW-CENTRO-01", Interface: "XGigabitEthernet0/0/1"}, B: model.IfRef{Device: "SW-CENTRO-02", Interface: "XGigabitEthernet0/0/1"}, BothSides: true},
			{A: model.IfRef{Device: "SW-CENTRO-01", Interface: "Eth-Trunk1"}, B: model.IfRef{Device: "SW-CENTRO-02", Interface: "Eth-Trunk1"}, BothSides: true},
		},
		IPs: []model.IPAddr{{Device: "SW-CENTRO-01", Interface: "Vlanif10", Address: netip.MustParsePrefix("192.0.2.200/24")}},
	}
	res := Build(view, nb, testRules(t))
	for _, c := range res.Plan.Changes {
		assert.NotEqual(t, model.KindCable, c.Kind, "%+v", c)
		assert.NotEqual(t, model.KindIP, c.Kind, "%+v", c)
	}
	assert.True(t, hasUnresolved(res, UnresolvedCableConflict, "SW-CENTRO-01|XGigabitEthernet0/0/1~SW-CENTRO-02|XGigabitEthernet0/0/1"))
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Action == ActionNotCabled && strings.Contains(r.Object, "Eth-Trunk1") }))
	assert.True(t, hasUnresolved(res, UnresolvedIPElsewhere, "192.0.2.200/24"))
	assert.True(t, cableable(if10GSFPP))
	assert.False(t, cableable("ieee802.11ac"))
}

func TestBuildCasosDaTerceiraRevisao(t *testing.T) {
	nb := &model.Intended{
		Devices: []model.Device{
			{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, Vendor: "Huawei", Model: "S6720",
				MgmtIP: netip.MustParseAddr("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 1}},
		},
		IPs: []model.IPAddr{
			{Device: "PE-01", Interface: "ge-0/0/1", Address: netip.MustParsePrefix("10.0.0.1/30"), NetBoxID: 7, VRF: "CLIENTE-A"},
			{Device: "PE-02", Interface: "ge-0/0/1", Address: netip.MustParsePrefix("10.0.0.5/30"), NetBoxID: 8},
			{Device: "PE-03", Interface: "ge-0/0/1", Address: netip.MustParsePrefix("10.0.0.5/30"), NetBoxID: 9},
		},
		Catalog: catalog(),
	}
	view := &model.View{
		Devices: []model.Device{
			// Só o modelo mudou, sem platform na fonte: o fabricante fica o do NetBox.
			{Name: "SW-CENTRO-01", MgmtIP: netip.MustParseAddr("192.0.2.2"), Model: "S5735-L48T4X", Vendor: "Huawei Technologies Co., Ltd."},
			{Name: "RB-CENTRO-07", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.7")},
			{Name: "RB-CENTRO-08", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.8")},
		},
		Interfaces: []model.Interface{
			{Device: "RB-CENTRO-07", Name: "bond1"},
			{Device: "RB-CENTRO-07", Name: "bond1.100", Parent: "bond1"},
			{Device: "RB-CENTRO-07", Name: "ether1"},
			{Device: "RB-CENTRO-07", Name: "ether2"},
			{Device: "RB-CENTRO-08", Name: "ether1"},
		},
		IPs: []model.IPAddr{
			{Device: "RB-CENTRO-07", Interface: "ether1", Address: netip.MustParsePrefix("10.0.0.1/30")},
			{Device: "RB-CENTRO-07", Interface: "ether2", Address: netip.MustParsePrefix("10.0.0.5/30")},
			// O IP de gerência do RB-08 aparece primeiro no RB-07.
			{Device: "RB-CENTRO-07", Interface: "bond1.100", Address: netip.MustParsePrefix("192.0.2.8/24")},
			{Device: "RB-CENTRO-08", Interface: "ether1", Address: netip.MustParsePrefix("192.0.2.8/24")},
		},
	}
	res := Build(view, nb, testRules(t))

	sub := changesOf(res, model.KindInterface, "RB-CENTRO-07|bond1.100")
	assert.Equal(t, "RB-CENTRO-07|bond1", sub[model.FieldParent].To, "VLAN sobre LAG tem pai, não lag")
	assert.NotContains(t, sub, model.FieldLAG)

	dev := changesOf(res, model.KindDevice, "SW-CENTRO-01")
	assert.Equal(t, "huawei-s5735-l48t4x", dev[model.FieldDeviceType].To)
	assert.Empty(t, changesOf(res, model.KindManufacturer, "huawei-technologies-co-ltd"))

	assert.True(t, hasUnresolved(res, UnresolvedIPElsewhere, "10.0.0.1/30"), "só existe numa VRF")
	assert.True(t, hasUnresolved(res, UnresolvedIPElsewhere, "10.0.0.5/30"), "dois na tabela global")
	assert.Empty(t, changesOf(res, model.KindIP, "10.0.0.1/30"))
	assert.Empty(t, changesOf(res, model.KindIP, "10.0.0.5/30"))

	assert.True(t, hasUnresolved(res, UnresolvedDuplicate, "192.0.2.8/24"))
	assert.NotContains(t, changesOf(res, model.KindDevice, "RB-CENTRO-08"), model.FieldPrimaryIP)
	assert.True(t, hasUnresolved(res, UnresolvedMgmtIP, "RB-CENTRO-08"))
}

func TestBuildCasosDaQuartaRevisao(t *testing.T) {
	cat := catalog()
	cat.Manufacturers = append(cat.Manufacturers, model.CatalogItem{ID: 3, Slug: "mikrotik-x", Name: "X"})
	cat.DeviceTypes = append(cat.DeviceTypes, model.CatalogItem{ID: 5, Slug: "mikrotik-ccr1036-8g-2s-plus", Name: "CCR1036-8G-2S+", Parent: "mikrotik"})
	nb := &model.Intended{
		Devices: []model.Device{
			{Name: "RB-CENTRO-01", Platform: model.PlatformRouterOSv7, Vendor: "MikroTik", Model: "CCR1036-8G-2S+",
				MgmtIP: netip.MustParseAddr("192.0.2.1"), IDs: model.ExternalIDs{NetBox: 1}},
		},
		Interfaces: []model.Interface{
			{Device: "RB-CENTRO-01", Name: "ether1", NetBoxID: 10, Description: "uplink"},
			{Device: "RB-CENTRO-01", Name: "ether2", NetBoxID: 11},
		},
		IPs: []model.IPAddr{
			{Device: "SW-X", Interface: "ether1", Address: netip.MustParsePrefix("192.168.88.1/24"), NetBoxID: 7},
			{Device: "RB-CENTRO-01", Interface: "ether2", Address: netip.MustParsePrefix("10.1.1.1/30"), NetBoxID: 8, VRF: "MGMT"},
		},
		Catalog: cat,
	}
	view := &model.View{
		Devices: []model.Device{{Name: "RB-CENTRO-01", Platform: model.PlatformRouterOSv7, Model: "CCR1036 8G 2S+",
			MgmtIP: netip.MustParseAddr("192.0.2.1")}},
		Interfaces: []model.Interface{
			{Device: "RB-CENTRO-01", Name: "ether1", Description: "uplink "},
			{Device: "RB-CENTRO-01", Name: "ether2"},
		},
		IPs: []model.IPAddr{
			{Device: "RB-CENTRO-01", Interface: "ether1", Address: netip.MustParsePrefix("192.168.88.1/24")},
			{Device: "RB-CENTRO-01", Interface: "ether2", Address: netip.MustParsePrefix("10.1.1.1/30")},
		},
	}
	res := Build(view, nb, testRules(t))
	assert.NotContains(t, changesOf(res, model.KindDevice, "RB-CENTRO-01"), model.FieldDeviceType, "mesmo modelo escrito de outro jeito")
	assert.NotContains(t, changesOf(res, model.KindInterface, "RB-CENTRO-01|ether1"), model.FieldDescription, "espaço no fim não é diferença")
	assert.True(t, hasUnresolved(res, UnresolvedIPElsewhere, "192.168.88.1/24"), "IP de outro device não é movido")
	assert.Empty(t, changesOf(res, model.KindIP, "192.168.88.1/24"))
	assert.False(t, hasUnresolved(res, UnresolvedIPElsewhere, "10.1.1.1/30"), "IP na interface certa, mesmo em VRF")
	assert.Empty(t, changesOf(res, model.KindIP, "10.1.1.1/30"))
	assert.Equal(t, "abc", trunc(" abc ", 10))
}

func TestBuildLinhaDeIPComDivergenciaDaMescla(t *testing.T) {
	nb := &model.Intended{Catalog: catalog()}
	view := &model.View{
		Devices:    []model.Device{{Name: "RB-CENTRO-01", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.1")}},
		Interfaces: []model.Interface{{Device: "RB-CENTRO-01", Name: "ether1"}},
		IPs:        []model.IPAddr{{Device: "RB-CENTRO-01", Interface: "ether1", Address: netip.MustParsePrefix("192.0.2.1/24")}},
		Divergences: []model.Divergence{{Kind: model.KindIP, Key: "RB-CENTRO-01|192.0.2.1", Field: "prefix", Reason: "especialista",
			Candidates: []model.Candidate{{Origin: model.OriginNetdisco, Value: "192.0.2.1/24"}, {Origin: model.OriginLibreNMS, Value: "192.0.2.1/30"}}}},
	}
	res := Build(view, nb, testRules(t))
	i := slices.IndexFunc(res.Rows, func(r Row) bool { return r.Sheet == SheetIPs && r.Field == model.FieldAddress })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "192.0.2.1/30", res.Rows[i].LibreNMS)
	assert.False(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Action == "divergência entre fontes" }), "sem linha repetida")
}

func TestBuildCasosDaQuintaRevisao(t *testing.T) {
	cat := catalog()
	cat.DeviceTypes = append(cat.DeviceTypes, model.CatalogItem{ID: 9, Slug: "huawei-s5720", Name: "S5720-28X", Parent: "huawei"})
	nb := &model.Intended{
		Devices: []model.Device{{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, Vendor: "Huawei", Model: "S6720",
			MgmtIP: netip.MustParseAddr("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 1}}},
		Interfaces: []model.Interface{
			// Porta já com a VLAN 300, que só existe num site: nada muda, e a
			// VLAN global não é criada.
			{Device: "SW-CENTRO-01", Name: "GigabitEthernet0/0/1", NetBoxID: 10, Mode: model.ModeAccess, NativeVLAN: ptr(uint16(300))},
			{Device: "SW-CENTRO-01", Name: "Eth-Trunk1", NetBoxID: 11, Type: "lag"},
			// Cadastrada como membro de LAG; agora é VLAN sobre o LAG.
			{Device: "SW-CENTRO-01", Name: "Eth-Trunk1.100", NetBoxID: 12, Type: "virtual", Parent: "Eth-Trunk1", ParentLAG: true},
		},
		VLANs:   []model.VLAN{{ID: 300, Name: "site", NetBoxID: 30, Scoped: true}},
		Catalog: cat,
	}
	view := &model.View{
		Devices: []model.Device{{Name: "SW-CENTRO-01", Platform: model.PlatformHuaweiVRP, Model: "S5720", MgmtIP: netip.MustParseAddr("192.0.2.2")}},
		Interfaces: []model.Interface{
			{Device: "SW-CENTRO-01", Name: "GigabitEthernet0/0/1", Mode: model.ModeAccess, NativeVLAN: ptr(uint16(300))},
			{Device: "SW-CENTRO-01", Name: "Eth-Trunk1"},
			{Device: "SW-CENTRO-01", Name: "Eth-Trunk1.100", Parent: "Eth-Trunk1"},
		},
	}
	res := Build(view, nb, testRules(t))
	dev := changesOf(res, model.KindDevice, "SW-CENTRO-01")
	assert.Equal(t, "huawei-s5720-2", dev[model.FieldDeviceType].To, "slug de outro modelo não é reaproveitado")
	assert.Equal(t, "S5720", changesOf(res, model.KindDeviceType, "huawei-s5720-2")[model.FieldName].To)
	assert.Empty(t, changesOf(res, model.KindVLAN, "300"))
	assert.Empty(t, changesOf(res, model.KindInterface, "SW-CENTRO-01|GigabitEthernet0/0/1"))
	sub := changesOf(res, model.KindInterface, "SW-CENTRO-01|Eth-Trunk1.100")
	assert.Equal(t, "SW-CENTRO-01|Eth-Trunk1", sub[model.FieldParent].To)
	assert.Equal(t, "", sub[model.FieldLAG].To, "lag antigo limpo")
	assert.Equal(t, "SW-CENTRO-01|Eth-Trunk1", sub[model.FieldLAG].From)

	// Mesmo modelo, platform trocada dentro do fabricante: tipo não muda.
	nb.Devices[0].Model, nb.Devices[0].Platform = "S5720-28X", ""
	view.Devices[0].Model = "S5720-28X"
	res = Build(view, nb, testRules(t))
	assert.NotContains(t, changesOf(res, model.KindDevice, "SW-CENTRO-01"), model.FieldDeviceType)
}

func TestModelKeyDistingueOMais(t *testing.T) {
	assert.Equal(t, modelKey("CCR1036 8G 2S+"), modelKey("ccr1036-8g-2s+"))
	assert.NotEqual(t, modelKey("CCR1009-7G-1C-1S"), modelKey("CCR1009-7G-1C-1S+"))
}

func TestBuildFabricanteEDeviceTypeSemColisao(t *testing.T) {
	cat := catalog()
	// Mesmo slug que o planejador calcularia, mas de outro fabricante.
	cat.DeviceTypes = append(cat.DeviceTypes, model.CatalogItem{ID: 9, Slug: "acme-x1", Name: "X1", Parent: "outro"})
	nb := &model.Intended{Catalog: cat}
	view := &model.View{Devices: []model.Device{
		{Name: "SW-CENTRO-10", Vendor: "Acme", Model: "X1", MgmtIP: netip.MustParseAddr("192.0.2.10")},
		{Name: "SW-CENTRO-11", Vendor: "ACME.", Model: "X2", MgmtIP: netip.MustParseAddr("192.0.2.11")},
	}}
	rules := testRules(t)
	rules.Roles = append(rules.Roles, config.RoleRule{Role: "sw", Name: "^SW-"})
	require.NoError(t, rules.Prepare())
	res := Build(view, nb, rules)
	assert.Equal(t, "acme-x1-2", changesOf(res, model.KindDevice, "SW-CENTRO-10")[model.FieldDeviceType].To)
	n := 0
	for _, c := range res.Plan.Changes {
		if c.Kind == model.KindManufacturer && c.Field == model.FieldName {
			n++
		}
	}
	assert.Equal(t, 1, n, "Acme e ACME. são o mesmo fabricante")
}

func TestJoinReasons(t *testing.T) {
	assert.Equal(t, "a; b", joinReasons("a", "b"))
	assert.Equal(t, "b", joinReasons("", "b"))
	assert.Equal(t, "a", joinReasons("a", " "))
}

func TestR9_VizinhoDesconhecidoVaiParaPendencias(t *testing.T) {
	view, nb := scenario()
	view.Interfaces = append(view.Interfaces, model.Interface{Device: "dev-06", Name: "GigabitEthernet0/0/48", Type: "ethernetCsmacd"})
	view.Links = append(view.Links,
		// A OLT anuncia o sysName padrão e nenhuma fonte a resolveu.
		model.Link{A: model.IfRef{Device: "ZXAN", Interface: "xgei_1/20/1"}, B: model.IfRef{Device: "dev-06", Interface: "GigabitEthernet0/0/48"},
			Source: model.LinkLLDP, RemoteIDs: []string{"02:00:00:00:00:33", "10.0.100.3"}},
		// Vizinho observado, mas sem site (já tem a própria pendência).
		model.Link{A: model.IfRef{Device: "DEV-99", Interface: "GigabitEthernet0/0/1"}, B: model.IfRef{Device: "RB-CENTRO-01", Interface: "ether1"}})

	res := Build(view, nb, testRules(t))

	key := "SW-NORTE-01|GigabitEthernet0/0/48~ZXAN|xgei_1/20/1"
	require.True(t, hasUnresolved(res, UnresolvedUnknownNeighbor, key), "%+v", res.Unresolved)
	i := slices.IndexFunc(res.Unresolved, func(u Unresolved) bool { return u.Key == key })
	for _, want := range []string{"ZXAN", "xgei_1/20/1", "02:00:00:00:00:33", "10.0.100.3", "lldp"} {
		assert.Contains(t, res.Unresolved[i].Detail, want)
	}
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Sheet == SheetUnresolved && r.Object == key }))
	for _, u := range res.Unresolved {
		assert.NotContains(t, u.Key, "DEV-99|GigabitEthernet0/0/1~", "device observado não é vizinho desconhecido")
	}
}

func TestR9_PortaDoVizinhoInexistenteVaiParaPendencias(t *testing.T) {
	view, nb := scenario()
	view.Interfaces = append(view.Interfaces, model.Interface{Device: "RB-CENTRO-01", Name: "ether2", Type: "ethernetCsmacd"})
	// O switch existe, mas a porta anunciada não (nome LLDP diferente).
	view.Links = append(view.Links, model.Link{A: model.IfRef{Device: "RB-CENTRO-01", Interface: "ether2"},
		B: model.IfRef{Device: "dev-06", Interface: "XGigabitEthernet0/0/9"}, Source: model.LinkLLDP})

	res := Build(view, nb, testRules(t))

	key := "RB-CENTRO-01|ether2~SW-NORTE-01|XGigabitEthernet0/0/9"
	require.True(t, hasUnresolved(res, UnresolvedNeighborPort, key), "%+v", res.Unresolved)
	for _, c := range res.Plan.Changes {
		assert.False(t, c.Kind == model.KindCable && c.Key == key, "porta inexistente não vira cabo")
	}
}

func TestR3_PendenciaDeVizinhoNaoDuplica(t *testing.T) {
	build := func() *Result {
		view, nb := scenario()
		view.Interfaces = append(view.Interfaces, model.Interface{Device: "dev-06", Name: "GigabitEthernet0/0/48"})
		// Rodar de novo dá a mesma pendência, uma só, com a mesma chave.
		view.Links = append(view.Links,
			model.Link{A: model.IfRef{Device: "dev-06", Interface: "GigabitEthernet0/0/48"}, B: model.IfRef{Device: "ZXAN", Interface: "xgei_1/20/1"},
				RemoteIDs: []string{"10.0.100.3"}})
		return Build(view, nb, testRules(t))
	}
	a, b := build(), build()
	assert.Equal(t, a.Unresolved, b.Unresolved)
	n := 0
	for _, u := range a.Unresolved {
		if u.Kind == UnresolvedUnknownNeighbor {
			n++
		}
	}
	assert.Equal(t, 1, n)
}

func TestVizinhoSemPendenciaFalsa(t *testing.T) {
	view, nb := scenario()
	nb.Devices = append(nb.Devices, model.Device{Name: "SW-ACESSO-09", Site: "POP-NORTE", Role: "SW", IDs: model.ExternalIDs{NetBox: 9}})
	nb.Interfaces = append(nb.Interfaces, model.Interface{Device: "SW-NORTE-01", Name: "GigabitEthernet0/0/47", NetBoxID: 75})
	view.Interfaces = append(view.Interfaces,
		model.Interface{Device: "dev-06", Name: "GigabitEthernet0/0/48"},
		model.Interface{Device: "RB-CENTRO-01", Name: "ether3"},
		model.Interface{Device: "RB-CENTRO-01", Name: "ether4"})
	view.Links = append(view.Links,
		// Device do NetBox que nenhuma fonte observa: não é desconhecido.
		model.Link{A: model.IfRef{Device: "dev-06", Interface: "GigabitEthernet0/0/48"}, B: model.IfRef{Device: "sw-acesso-09", Interface: "ge1"}},
		// Vizinho conhecido sem porta anunciada: nada a conferir.
		model.Link{A: model.IfRef{Device: "RB-CENTRO-01", Interface: "ether3"}, B: model.IfRef{Device: "dev-06"}},
		// Porta cadastrada no NetBox, só não observada.
		model.Link{A: model.IfRef{Device: "RB-CENTRO-01", Interface: "ether4"}, B: model.IfRef{Device: "dev-06", Interface: "GigabitEthernet0/0/47"}})

	for name, res := range map[string]*Result{"completa": Build(view, nb, testRules(t)), "parcial": BuildPartial(view, nb, testRules(t))} {
		for _, u := range res.Unresolved {
			assert.NotContains(t, []string{UnresolvedUnknownNeighbor, UnresolvedNeighborPort}, u.Kind, "%s: %+v", name, u)
		}
	}

	// Na importação parcial, o vizinho fora do escopo não vira pendência.
	view2, nb2 := scenario()
	view2.Interfaces = append(view2.Interfaces, model.Interface{Device: "dev-06", Name: "GigabitEthernet0/0/48"})
	view2.Links = append(view2.Links, model.Link{A: model.IfRef{Device: "dev-06", Interface: "GigabitEthernet0/0/48"}, B: model.IfRef{Device: "ZXAN", Interface: "x"}})
	for _, u := range BuildPartial(view2, nb2, testRules(t)).Unresolved {
		assert.NotEqual(t, UnresolvedUnknownNeighbor, u.Kind)
	}
}
