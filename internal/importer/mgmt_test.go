package importer

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// oltSemPrimario é um device que já existe no NetBox sem IP primário e que
// as fontes conhecem pelo IP do SNMP sem informá-lo em nenhuma interface
// (OLT com gerência fora de banda, IP público).
func oltSemPrimario() (*model.View, *model.Intended) {
	nb := &model.Intended{
		Devices: []model.Device{{Name: "OLT-CENTRO-01", Platform: model.PlatformZTEZXAN, Site: "pop-centro", Role: "olt",
			Tags: []string{model.TagImported}, IDs: model.ExternalIDs{NetBox: 7}}},
		Interfaces: []model.Interface{{Device: "OLT-CENTRO-01", Name: "gei_1/3/1", NetBoxID: 71, Type: "1000base-x-sfp"}},
		Catalog:    catalog(),
	}
	view := &model.View{
		Devices: []model.Device{{Name: "OLT-CENTRO-01", Platform: model.PlatformZTEZXAN, MgmtIP: netip.MustParseAddr("203.0.113.7"),
			FieldOrigins: map[string]model.Origin{"mgmt_ip": model.OriginLibreNMS}}},
		Interfaces: []model.Interface{{Device: "OLT-CENTRO-01", Name: "gei_1/3/1"}},
	}
	return view, nb
}

func TestIPGerenciaSemInterfaceViraMgmt(t *testing.T) {
	view, nb := oltSemPrimario()
	// Device novo nas mesmas condições.
	view.Devices = append(view.Devices, model.Device{Name: "RB-CENTRO-30", Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr("192.0.2.30")})
	res := Build(view, nb, testRules(t))

	assert.False(t, hasUnresolved(res, UnresolvedMgmtIP, "OLT-CENTRO-01"))
	it := changesOf(res, model.KindInterface, "OLT-CENTRO-01|mgmt")
	assert.Equal(t, model.OpCreate, it[model.FieldName].Op)
	assert.Equal(t, ifVirtual, it[model.FieldType].To)
	assert.Equal(t, MgmtDescription, it[model.FieldDescription].To)
	ip := changesOf(res, model.KindIP, "203.0.113.7/32")
	assert.Equal(t, "OLT-CENTRO-01|mgmt", ip[model.FieldInterface].To)
	assert.Equal(t, model.OriginLibreNMS, ip[model.FieldInterface].Origin)
	prim := changesOf(res, model.KindDevice, "OLT-CENTRO-01")[model.FieldPrimaryIP]
	assert.Equal(t, model.OpUpdate, prim.Op)
	assert.Equal(t, 7, prim.ObjectID)
	assert.Equal(t, "203.0.113.7/32", prim.To)

	assert.False(t, hasUnresolved(res, UnresolvedMgmtIP, "RB-CENTRO-30"))
	assert.Equal(t, "RB-CENTRO-30|mgmt", changesOf(res, model.KindIP, "192.0.2.30/32")[model.FieldInterface].To)
	assert.Equal(t, "192.0.2.30/32", changesOf(res, model.KindDevice, "RB-CENTRO-30")[model.FieldPrimaryIP].To)

	// A visão de quem chamou não muda.
	assert.Len(t, view.Interfaces, 1)
	assert.Empty(t, view.IPs)
}

func TestIPGerenciaJaNumaInterfaceDoNetBox(t *testing.T) {
	view, nb := oltSemPrimario()
	// O NetBox já tem o IP numa interface do device que as fontes não
	// informam: ela é usada, com a máscara do NetBox, e mgmt não nasce.
	nb.Interfaces = append(nb.Interfaces, model.Interface{Device: "OLT-CENTRO-01", Name: "vlan100", NetBoxID: 72, Type: "virtual"})
	nb.IPs = []model.IPAddr{{Device: "OLT-CENTRO-01", Interface: "vlan100", Address: netip.MustParsePrefix("203.0.113.7/29"), NetBoxID: 90}}
	res := Build(view, nb, testRules(t))

	assert.Empty(t, changesOf(res, model.KindInterface, "OLT-CENTRO-01|mgmt"))
	assert.Empty(t, changesOf(res, model.KindIP, "203.0.113.7/29"))
	assert.Equal(t, "203.0.113.7/29", changesOf(res, model.KindDevice, "OLT-CENTRO-01")[model.FieldPrimaryIP].To)
	assert.Empty(t, res.Unresolved)
}

func TestIPGerenciaDeOutroDeviceSegueNaoResolvido(t *testing.T) {
	// Visto numa interface de outro device da visão.
	view, nb := oltSemPrimario()
	view.Devices = append(view.Devices, model.Device{Name: "RB-CENTRO-31", Platform: model.PlatformRouterOSv7})
	view.Interfaces = append(view.Interfaces, model.Interface{Device: "RB-CENTRO-31", Name: "ether1"})
	view.IPs = []model.IPAddr{{Device: "RB-CENTRO-31", Interface: "ether1", Address: netip.MustParsePrefix("203.0.113.7/30")}}
	res := Build(view, nb, testRules(t))
	assert.True(t, hasUnresolved(res, UnresolvedMgmtIP, "OLT-CENTRO-01"))
	assert.Empty(t, changesOf(res, model.KindInterface, "OLT-CENTRO-01|mgmt"))
	assert.NotContains(t, changesOf(res, model.KindDevice, "OLT-CENTRO-01"), model.FieldPrimaryIP)

	// No NetBox, em outro device: a mgmt nasce, mas o IP não sai de lá (R9).
	view, nb = oltSemPrimario()
	nb.Devices = append(nb.Devices, model.Device{Name: "SW-CENTRO-40", IDs: model.ExternalIDs{NetBox: 40}})
	nb.IPs = []model.IPAddr{{Device: "SW-CENTRO-40", Interface: "Vlanif1", Address: netip.MustParsePrefix("203.0.113.7/32"), NetBoxID: 91}}
	res = Build(view, nb, testRules(t))
	assert.True(t, hasUnresolved(res, UnresolvedIPElsewhere, "203.0.113.7/32"))
	assert.True(t, hasUnresolved(res, UnresolvedMgmtIP, "OLT-CENTRO-01"))
	assert.Empty(t, changesOf(res, model.KindIP, "203.0.113.7/32"))
	assert.NotContains(t, changesOf(res, model.KindDevice, "OLT-CENTRO-01"), model.FieldPrimaryIP)
}

// depoisDaMgmt é o NetBox depois de gravada a interface mgmt do
// oltSemPrimario.
func depoisDaMgmt(nb *model.Intended) {
	nb.Devices[0].MgmtIP = netip.MustParseAddr("203.0.113.7")
	nb.Interfaces = append(nb.Interfaces, model.Interface{Device: "OLT-CENTRO-01", Name: "mgmt", NetBoxID: 73, Type: ifVirtual,
		Description: MgmtDescription, Tags: []string{model.TagImported}})
	nb.IPs = []model.IPAddr{{Device: "OLT-CENTRO-01", Interface: "mgmt", Address: netip.MustParsePrefix("203.0.113.7/32"), NetBoxID: 92}}
}

func TestR_IPGerenciaNaMgmtNaoDuplica(t *testing.T) {
	view, nb := oltSemPrimario()
	depoisDaMgmt(nb)
	res := Build(view, nb, testRules(t))

	assert.Empty(t, changesOf(res, model.KindInterface, "OLT-CENTRO-01|mgmt"), "mgmt já existe (R3)")
	assert.Empty(t, changesOf(res, model.KindIP, "203.0.113.7/32"))
	assert.Empty(t, changesOf(res, model.KindDevice, "OLT-CENTRO-01"))
	assert.Empty(t, res.Unresolved)
	assert.False(t, slices.ContainsFunc(res.Rows, func(r Row) bool {
		return r.Action == ActionNotObserved && strings.Contains(r.Object, "mgmt")
	}), "a mgmt segue observada")
}

func TestR_IPGerenciaNaMgmtNaoMudaProtegidos(t *testing.T) {
	view, nb := oltSemPrimario()
	res := Build(view, nb, testRules(t))
	dev := changesOf(res, model.KindDevice, "OLT-CENTRO-01")
	require.Contains(t, dev, model.FieldPrimaryIP)
	for _, f := range []string{model.FieldName, model.FieldSite, model.FieldRole, model.FieldTags} {
		assert.NotContains(t, dev, f, "R5: %s do device existente não muda", f)
	}
}

func TestIPGerenciaVistoDepoisNumaPortaNaoMove(t *testing.T) {
	view, nb := oltSemPrimario()
	depoisDaMgmt(nb)
	// O SNMP passa a informar o IP numa porta: mover é decisão de pessoa.
	view.IPs = []model.IPAddr{{Device: "OLT-CENTRO-01", Interface: "gei_1/3/1", Address: netip.MustParsePrefix("203.0.113.7/32")}}
	res := Build(view, nb, testRules(t))

	assert.True(t, hasUnresolved(res, UnresolvedIPElsewhere, "203.0.113.7/32"))
	assert.Empty(t, changesOf(res, model.KindIP, "203.0.113.7/32"))
	assert.Empty(t, changesOf(res, model.KindDevice, "OLT-CENTRO-01"), "o primário continua")
	assert.False(t, hasUnresolved(res, UnresolvedMgmtIP, "OLT-CENTRO-01"))
}

func TestInterfaceRealChamadaMgmtSegueOObservado(t *testing.T) {
	view, nb := oltSemPrimario()
	depoisDaMgmt(nb)
	// A mgmt é uma interface real (sem a descrição do Palantir): o IP
	// visto noutra porta muda de interface, como qualquer IP (R5).
	nb.Interfaces[len(nb.Interfaces)-1].Description = "gerência fora de banda"
	view.IPs = []model.IPAddr{{Device: "OLT-CENTRO-01", Interface: "gei_1/3/1", Address: netip.MustParsePrefix("203.0.113.7/32")}}
	res := Build(view, nb, testRules(t))

	assert.False(t, hasUnresolved(res, UnresolvedIPElsewhere, "203.0.113.7/32"))
	assert.Equal(t, "OLT-CENTRO-01|gei_1/3/1", changesOf(res, model.KindIP, "203.0.113.7/32")[model.FieldInterface].To)
}
