package importer

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestDeclaradoPeloPortalCriaComSiteRolePerfilETag(t *testing.T) {
	view, nb := scenario()
	decl := map[netip.Addr]Declared{netip.MustParseAddr("203.0.113.9"): {
		Site: "pop-norte", Role: "sw", Profile: "padrao-huawei", Description: "switch do galpão", By: "chefe"}}
	res := BuildWith(view, nb, testRules(t), Options{Declared: decl})

	assert.False(t, hasUnresolved(res, UnresolvedNoSite, "DEV-99"))
	dev := changesOf(res, model.KindDevice, "DEV-99")
	require.NotEmpty(t, dev)
	assert.Equal(t, "pop-norte", dev[model.FieldSite].To)
	assert.Equal(t, "sw", dev[model.FieldRole].To)
	assert.Equal(t, "padrao-huawei", dev[model.FieldCredentialProfile].To)
	assert.Equal(t, "switch do galpão", dev[model.FieldDescription].To)
	assert.Equal(t, model.TagImported+","+model.TagMonitor, dev[model.FieldTags].To, "tag monitorar para o provisionamento (R7)")
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool {
		return r.Object == "DEV-99" && r.Field == model.FieldSite && r.Reason == "cadastro de chefe no portal"
	}), "a regra registra quem cadastrou (R9)")
}

func TestDeclaradoSemSiteUsaARegraEAprovacaoVenceOPortal(t *testing.T) {
	view, nb := scenario()
	// RB-CENTRO-01 tem regra de site; o cadastro só traz a role.
	ip := netip.MustParseAddr("192.0.2.1")
	res := BuildWith(view, nb, testRules(t), Options{Declared: map[netip.Addr]Declared{ip: {Role: "olt", Profile: "p", By: "chefe"}}})
	dev := changesOf(res, model.KindDevice, "RB-CENTRO-01")
	assert.Equal(t, "pop-centro", dev[model.FieldSite].To)
	assert.Equal(t, "olt", dev[model.FieldRole].To)

	// A aprovação de uma pendência vale sobre o cadastro.
	res = BuildWith(view, nb, testRules(t), Options{
		Declared:  map[netip.Addr]Declared{ip: {Role: "olt", Profile: "p", By: "chefe"}},
		Overrides: map[string]Override{"RB-CENTRO-01": {Role: "sw", By: "outro"}},
	})
	assert.Equal(t, "sw", changesOf(res, model.KindDevice, "RB-CENTRO-01")[model.FieldRole].To)
}

func TestR5_DeclaradoNaoMudaDeviceExistente(t *testing.T) {
	view, nb := scenario()
	// dev-06 (198.51.100.1) já existe no NetBox como SW-NORTE-01.
	decl := map[netip.Addr]Declared{netip.MustParseAddr("198.51.100.1"): {Site: "pop-centro", Role: "olt", Profile: "outro", By: "chefe"}}
	res := BuildWith(view, nb, testRules(t), Options{Declared: decl})
	assert.Equal(t, Build(view, nb, testRules(t)).Plan.Changes, res.Plan.Changes, "cadastro de device existente não muda o plano")
}

func TestSemDeclaracaoNaoGanhaMonitorar(t *testing.T) {
	view, nb := scenario()
	dev := changesOf(Build(view, nb, testRules(t)), model.KindDevice, "RB-CENTRO-01")
	assert.Equal(t, model.TagImported, dev[model.FieldTags].To)
	assert.NotContains(t, dev, model.FieldCredentialProfile)
}

func TestDeclaradoGaranteATagMonitorar(t *testing.T) {
	view, nb := scenario()
	nb.Catalog.Tags = slices.DeleteFunc(slices.Clone(nb.Catalog.Tags), func(i model.CatalogItem) bool { return i.Slug == model.TagMonitor })
	decl := map[netip.Addr]Declared{netip.MustParseAddr("203.0.113.9"): {Site: "pop-norte", Role: "sw", Profile: "p", By: "chefe"}}
	res := BuildWith(view, nb, testRules(t), Options{Declared: decl})
	tag := changesOf(res, model.KindTag, model.TagMonitor)
	require.NotEmpty(t, tag, "sem a tag no NetBox, o plano a cria antes do device")
	assert.Equal(t, model.TagMonitor, tag[model.FieldName].To)
	assert.Empty(t, changesOf(Build(view, nb, testRules(t)), model.KindTag, model.TagMonitor), "sem cadastro, nada muda")
}

func TestR0_DescobertoNaoCriaSozinho(t *testing.T) {
	view, nb := scenario()
	ip := netip.MustParseAddr("203.0.113.9") // DEV-99: só as ferramentas veem
	res := BuildWith(view, nb, testRules(t), Options{RequireDeclared: true})

	assert.Empty(t, changesOf(res, model.KindDevice, "DEV-99"), "fora do cadastro nada é criado")
	i := slices.IndexFunc(res.Unresolved, func(u Unresolved) bool { return u.Kind == UnresolvedDiscovered && u.Key == "DEV-99" })
	require.GreaterOrEqual(t, i, 0, "vira pendência para aprovação no portal")
	assert.Equal(t, ip.String(), res.Unresolved[i].Attrs["ip"])
	assert.Equal(t, model.PlatformHuaweiVRP, res.Unresolved[i].Attrs["platform"])
	assert.False(t, hasUnresolved(res, UnresolvedNoSite, "DEV-99"), "sem cadastro, nem chega a pedir site")

	// Declarado no cadastro: criado como antes.
	res = BuildWith(view, nb, testRules(t), Options{RequireDeclared: true,
		Declared: map[netip.Addr]Declared{ip: {Site: "pop-norte", Role: "sw", By: "chefe"}}})
	assert.NotEmpty(t, changesOf(res, model.KindDevice, "DEV-99"))
	assert.False(t, hasUnresolved(res, UnresolvedDiscovered, "DEV-99"))

	// Device que já existe no NetBox (casa pelo IP) não é descoberto: segue
	// atualizado pelo observado.
	assert.False(t, hasUnresolved(res, UnresolvedDiscovered, "dev-06"))
}

func TestR5_ObservadoNaoMudaCampoDoPortal(t *testing.T) {
	view, nb := scenario()
	ip := netip.MustParseAddr("198.51.100.1") // dev-06, SW-NORTE-01 no NetBox
	i := slices.IndexFunc(view.Devices, func(d model.Device) bool { return d.MgmtIP == ip })
	require.GreaterOrEqual(t, i, 0)
	j := slices.IndexFunc(nb.Devices, func(d model.Device) bool { return d.MgmtIP == ip })
	require.GreaterOrEqual(t, j, 0)
	view.Devices[i].Platform = "routeros-v7"
	view.Devices[i].Model = "CCR2004-16G-2S+"
	name := nb.Devices[j].Name

	free := BuildWith(view, nb, testRules(t), Options{})
	assert.Contains(t, changesOf(free, model.KindDevice, name), model.FieldPlatform, "fora do cadastro, o observado vence (R5)")

	res := BuildWith(view, nb, testRules(t), Options{Owned: map[int]netip.Addr{nb.Devices[j].IDs.NetBox: ip}})
	dev := changesOf(res, model.KindDevice, name)
	assert.NotContains(t, dev, model.FieldPlatform, "campo do portal: o cadastro decide (ADR 0010)")
	assert.NotContains(t, dev, model.FieldDeviceType)
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool {
		return r.Object == name && r.Field == model.FieldPlatform && r.Reason == reasonOwned+" (observado: routeros-v7)"
	}), "a diferença fica na planilha (R9)")
}
