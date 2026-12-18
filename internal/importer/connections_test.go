package importer

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func ifr(d, i string) model.IfRef { return model.IfRef{Device: d, Interface: i} }

// conexoes: três RBs no NetBox e na visão. Cabos A-B (dois, viram bundle),
// A-C em desativação (reaparece), B-C sumido, A-fora (device não
// observado) e um enlace sem fio novo A-C.
func conexoes() (*model.View, *model.Intended) {
	devs := []struct {
		name string
		ip   string
		id   int
	}{{"RB-A", "192.0.2.10", 1}, {"RB-B", "192.0.2.11", 2}, {"RB-C", "192.0.2.12", 3}}
	view := &model.View{}
	nb := &model.Intended{Catalog: catalog()}
	ifID := 100
	for _, d := range devs {
		view.Devices = append(view.Devices, model.Device{Name: d.name, Platform: model.PlatformRouterOSv7, MgmtIP: netip.MustParseAddr(d.ip)})
		nb.Devices = append(nb.Devices, model.Device{Name: d.name, Site: "POP-CENTRO", Role: "RB", Platform: model.PlatformRouterOSv7,
			MgmtIP: netip.MustParseAddr(d.ip), IDs: model.ExternalIDs{NetBox: d.id}})
		for _, n := range []string{"ether1", "ether2", "ether3", "ether4", "ether5", "wlan1"} {
			typ, viewTyp := if1000T, "ethernetCsmacd"
			if n == "wlan1" {
				typ, viewTyp = "ieee802.11ac", "ieee80211"
			}
			ifID++
			nb.Interfaces = append(nb.Interfaces, model.Interface{Device: d.name, Name: n, Type: typ, NetBoxID: ifID, Cabled: n != "wlan1"})
			view.Interfaces = append(view.Interfaces, model.Interface{Device: d.name, Name: n, Type: viewTyp})
		}
	}
	nb.Devices = append(nb.Devices, model.Device{Name: "SW-FORA", Site: "POP-CENTRO", Role: "SW", MgmtIP: netip.MustParseAddr("192.0.2.99"), IDs: model.ExternalIDs{NetBox: 9}})
	nb.Interfaces = append(nb.Interfaces, model.Interface{Device: "SW-FORA", Name: "ge1", NetBoxID: 999, Cabled: true})
	cabo := func(id int, a, b model.IfRef, status string) model.Link {
		return model.Link{A: a, B: b, BothSides: true, NetBoxID: id, Status: status}
	}
	nb.Links = []model.Link{
		cabo(10, ifr("RB-A", "ether1"), ifr("RB-B", "ether1"), model.LinkConnected),
		cabo(11, ifr("RB-A", "ether2"), ifr("RB-B", "ether2"), model.LinkConnected),
		cabo(12, ifr("RB-A", "ether3"), ifr("RB-C", "ether3"), model.LinkDecommissioning),
		cabo(13, ifr("RB-B", "ether4"), ifr("RB-C", "ether4"), model.LinkConnected),
		cabo(14, ifr("RB-A", "ether5"), ifr("SW-FORA", "ge1"), model.LinkConnected),
	}
	view.Links = []model.Link{
		{A: ifr("RB-A", "ether1"), B: ifr("RB-B", "ether1"), BothSides: true, Source: model.LinkLLDP},
		{A: ifr("RB-B", "ether2"), B: ifr("RB-A", "ether2"), BothSides: true, Source: model.LinkLLDP},
		{A: ifr("RB-C", "ether3"), B: ifr("RB-A", "ether3"), Source: model.LinkLLDP}, // um lado só
		{A: ifr("RB-A", "wlan1"), B: ifr("RB-C", "wlan1"), BothSides: true, Source: model.LinkLLDP},
	}
	return view, nb
}

const bundleAB = "RB-A ↔ RB-B"

func TestConexaoSemFioViraWirelessLink(t *testing.T) {
	view, nb := conexoes()
	res := Build(view, nb, testRules(t))
	wl := changesOf(res, model.KindWirelessLink, "RB-A|wlan1~RB-C|wlan1")
	require.NotEmpty(t, wl)
	assert.Equal(t, "RB-A|wlan1", wl[model.FieldA].To)
	assert.Equal(t, "RB-C|wlan1", wl[model.FieldB].To)
	assert.Equal(t, model.TagImported, wl[model.FieldTags].To)
	assert.Empty(t, changesOf(res, model.KindCable, "RB-A|wlan1~RB-C|wlan1"))

	// Já existe como wireless link: nada a criar (R3).
	nb.Links = append(nb.Links, model.Link{A: ifr("RB-A", "wlan1"), B: ifr("RB-C", "wlan1"), Wireless: true, NetBoxID: 7, Status: model.LinkConnected, BothSides: true})
	assert.Empty(t, changesOf(Build(view, nb, testRules(t)), model.KindWirelessLink, "RB-A|wlan1~RB-C|wlan1"))
}

func TestConexaoEmDesativacaoQueReapareceVolta(t *testing.T) {
	view, nb := conexoes()
	res := Build(view, nb, testRules(t))
	c := changesOf(res, model.KindCable, "RB-A|ether3~RB-C|ether3")
	require.Contains(t, c, model.FieldStatus)
	assert.Equal(t, model.OpUpdate, c[model.FieldStatus].Op)
	assert.Equal(t, 12, c[model.FieldStatus].ObjectID)
	assert.Equal(t, model.LinkConnected, c[model.FieldStatus].To)
	assert.NotContains(t, c, model.FieldA, "não cria outro cabo (R3)")
}

func TestPresencaDasConexoesAcompanhadas(t *testing.T) {
	view, nb := conexoes()
	res := Build(view, nb, testRules(t))
	assert.Equal(t, map[string]bool{"cable:10": true, "cable:11": true, "cable:13": false}, res.Presence,
		"em desativação e cabo para device não observado ficam fora")

	// Device que falhou na leitura: as conexões dele não contam ausência (R11).
	view.Failures = []model.Failure{{Device: "RB-B", Error: "timeout"}}
	assert.Equal(t, map[string]bool{}, Build(view, nb, testRules(t)).Presence)
}

func TestPresencaSoDeDeviceQueVeVizinhos(t *testing.T) {
	view, nb := conexoes()
	// Nenhum device vê vizinhos (LLDP desligado, fonte sem enlaces): não dá
	// para saber se uma conexão sumiu, e nenhuma é acompanhada.
	view.Links = nil
	assert.Empty(t, Build(view, nb, testRules(t)).Presence)
}

// O lado que vê o vizinho sem a porta (vazia ou com um nome que o device
// não tem) ainda confirma o cabo daquela porta para aquele device: o cabo
// não é dado como ausente nem retirado (R4).
func TestR4_PortaRemotaNaoIdentificadaNaoRetiraCabo(t *testing.T) {
	for _, port := range []string{"", "uplink para rb-b"} {
		view, nb := conexoes()
		view.Links = append(view.Links, model.Link{A: ifr("RB-C", "ether4"), B: ifr("RB-B", port)})
		res := Build(view, nb, testRules(t))
		assert.True(t, res.Presence["cable:13"], "porta remota %q", port)
	}
}

// Porta remota identificada e diferente da do cabo não confirma o cabo.
func TestPresencaComOutraPortaDoVizinhoNaoConfirmaCabo(t *testing.T) {
	view, nb := conexoes()
	view.Links = append(view.Links, model.Link{A: ifr("RB-C", "ether4"), B: ifr("RB-B", "ether5")})
	assert.False(t, Build(view, nb, testRules(t)).Presence["cable:13"])
}

func TestR4_RetirarConexaoNaoApaga(t *testing.T) {
	view, nb := conexoes()
	res := Build(view, nb, testRules(t))
	n := len(res.Plan.Changes)
	RetireLinks(res, nb, []string{"cable:13", "cable:10", "cable:404"})
	added := res.Plan.Changes[n:]
	require.Len(t, added, 1, "só a que continua ausente; a vista e a que não existe ficam")
	c := added[0]
	assert.Equal(t, model.KindCable, c.Kind)
	assert.Equal(t, model.OpUpdate, c.Op)
	assert.Equal(t, 13, c.ObjectID)
	assert.Equal(t, model.FieldStatus, c.Field)
	assert.Equal(t, model.LinkDecommissioning, c.To)
	for _, ch := range res.Plan.Changes {
		assert.Contains(t, []model.Op{model.OpCreate, model.OpUpdate}, ch.Op)
	}
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool { return r.Object == "RB-B|ether4~RB-C|ether4" && r.Field == model.FieldStatus }),
		"a retirada vai para a planilha (R9)")
}

func TestBundleDosCabosEntreOMesmoPar(t *testing.T) {
	view, nb := conexoes()
	res := Build(view, nb, testRules(t))
	b := changesOf(res, model.KindCableBundle, bundleAB)
	require.NotEmpty(t, b)
	assert.Equal(t, bundleAB, b[model.FieldName].To)
	for _, k := range []struct {
		key string
		id  int
	}{{"RB-A|ether1~RB-B|ether1", 10}, {"RB-A|ether2~RB-B|ether2", 11}} {
		c := changesOf(res, model.KindCable, k.key)
		assert.Equal(t, bundleAB, c[model.FieldBundle].To, k.key)
		assert.Equal(t, k.id, c[model.FieldBundle].ObjectID)
	}
	assert.Empty(t, changesOf(res, model.KindCableBundle, "RB-B ↔ RB-C"), "um cabo só no par não vira bundle")

	// Bundle já existe e um cabo já está em outro bundle: só o outro entra (R5).
	nb.Catalog.CableBundles = []model.CatalogItem{{ID: 3, Slug: bundleAB, Name: bundleAB}}
	nb.Links[1].Bundle = "feixe-manual"
	res = Build(view, nb, testRules(t))
	assert.Empty(t, changesOf(res, model.KindCableBundle, bundleAB))
	assert.Equal(t, bundleAB, changesOf(res, model.KindCable, "RB-A|ether1~RB-B|ether1")[model.FieldBundle].To)
	assert.NotContains(t, changesOf(res, model.KindCable, "RB-A|ether2~RB-B|ether2"), model.FieldBundle)

	// Já no bundle certo: nada (R3).
	nb.Links[0].Bundle = bundleAB
	assert.NotContains(t, changesOf(Build(view, nb, testRules(t)), model.KindCable, "RB-A|ether1~RB-B|ether1"), model.FieldBundle)
}

func TestSemAcessoAWirelessEBundlesNadaECriado(t *testing.T) {
	view, nb := conexoes()
	nb.Unreadable = []string{"wireless-links", "cable-bundles"}
	res := Build(view, nb, testRules(t))
	assert.Empty(t, changesOf(res, model.KindWirelessLink, "RB-A|wlan1~RB-C|wlan1"))
	assert.Empty(t, changesOf(res, model.KindCableBundle, bundleAB))
	assert.NotContains(t, changesOf(res, model.KindCable, "RB-A|ether1~RB-B|ether1"), model.FieldBundle)
}

func TestInterfaceSemFioObservadaETipoSemFio(t *testing.T) {
	typ, exact := ifType(model.PlatformRouterOSv7, model.Interface{Name: "wlan1", Type: "ieee80211"}, false)
	assert.Equal(t, ifWireless, typ)
	assert.True(t, exact)
	typ, _ = ifType(model.PlatformRouterOSv7, model.Interface{Name: "wlan2"}, false)
	assert.Equal(t, ifWireless, typ)
}

func TestImportacaoParcialSoFazBundleDoProprioDevice(t *testing.T) {
	view, nb := conexoes()
	// Escopo só RB-C: o par A-B fica de fora.
	view.Devices = slices.DeleteFunc(view.Devices, func(d model.Device) bool { return d.Name != "RB-C" })
	res := BuildPartial(view, nb, testRules(t))
	assert.Empty(t, changesOf(res, model.KindCableBundle, bundleAB))
	assert.NotContains(t, changesOf(res, model.KindCable, "RB-A|ether1~RB-B|ether1"), model.FieldBundle)
}
