package importer

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Conexões do NetBox (M4.7): wireless links, bundles de cabos e o status
// das conexões que somem e voltam. Nada é apagado (R4): retirar é passar
// a conexão para decommissioning.

// newCable é um cabo criado nesta importação, entre os devices a e b.
type newCable struct{ a, b, key string }

// ConnectionKey identifica uma conexão do NetBox pelo id: cable:<id> ou
// wireless:<id> (a chave de link_absences).
func ConnectionKey(l model.Link) string {
	if l.Wireless {
		return fmt.Sprintf("wireless:%d", l.NetBoxID)
	}
	return fmt.Sprintf("cable:%d", l.NetBoxID)
}

func connectionKind(l model.Link) string {
	if l.Wireless {
		return model.KindWirelessLink
	}
	return model.KindCable
}

func nbLinkKey(l model.Link) string {
	return linkKey(model.InterfaceKey(l.A.Device, l.A.Interface), model.InterfaceKey(l.B.Device, l.B.Interface))
}

func isWireless(typ string) bool {
	return strings.HasPrefix(typ, "ieee802.11") || typ == ifWireless
}

// unreadable: a lista opcional do NetBox não pôde ser lida (sem permissão
// do token); o plano não cria esses objetos.
func (p *planner) unreadable(list string) bool {
	return slices.Contains(p.nb.Unreadable, list)
}

// connections devolve para connected as conexões em decommissioning que
// voltaram a ser vistas, calcula a presença das ativas e planeja os
// bundles.
func (p *planner) connections() {
	observed := map[string]bool{}  // linkKey com nomes do NetBox, visto por qualquer lado
	neighbors := map[string]bool{} // devices (nome no NetBox) que informaram algum vizinho
	// Porta local que vê o device vizinho sem dizer qual porta dele (vazia
	// ou com um nome que ele não tem): confirma o cabo daquela porta para
	// aquele device, qualquer que seja a porta do outro lado (R4).
	towards := map[string]bool{} // InterfaceKey local + "~" + device vizinho
	for _, l := range p.view.Links {
		da, okA := p.devName[l.A.Device]
		db, okB := p.devName[l.B.Device]
		if okA {
			neighbors[da] = true
		}
		if okB {
			neighbors[db] = true
		}
		if !okA || !okB {
			continue
		}
		a, b := model.InterfaceKey(da, l.A.Interface), model.InterfaceKey(db, l.B.Interface)
		observed[linkKey(a, b)] = true
		if p.unidentified(db, l.B.Interface) && !p.unidentified(da, l.A.Interface) {
			towards[a+"~"+db] = true
		}
		if p.unidentified(da, l.A.Interface) && !p.unidentified(db, l.B.Interface) {
			towards[b+"~"+da] = true
		}
	}
	seen := func(l model.Link) bool {
		a, b := model.InterfaceKey(l.A.Device, l.A.Interface), model.InterfaceKey(l.B.Device, l.B.Interface)
		return observed[linkKey(a, b)] || towards[a+"~"+l.B.Device] || towards[b+"~"+l.A.Device]
	}
	read := map[string]bool{} // devices observados e lidos sem falha
	for _, n := range p.devName {
		read[n] = true
	}
	for _, f := range p.view.Failures {
		if n, ok := p.devName[f.Device]; ok {
			read[n] = false
		}
	}
	p.res.Presence = map[string]bool{}
	for _, l := range p.nb.Links {
		k := nbLinkKey(l)
		switch l.Status {
		case model.LinkDecommissioning:
			if observed[k] {
				p.change(SheetLinks, model.Change{Kind: connectionKind(l), Op: model.OpUpdate, Key: k, ObjectID: l.NetBoxID,
					Field: model.FieldStatus, From: model.LinkDecommissioning, To: model.LinkConnected,
					Reason: "a conexão foi vista de novo"}, model.KindCable, k, "")
			}
		case model.LinkConnected:
			a, b := l.A.Device, l.B.Device
			if !read[a] || !read[b] || (!neighbors[a] && !neighbors[b]) {
				continue // não dá para saber se sumiu
			}
			p.res.Presence[ConnectionKey(l)] = seen(l)
		}
	}
	p.bundles()
}

// unidentified diz se a porta de um device não foi identificada: vazia, ou
// com um nome que o device não tem (nem observado, nem no NetBox), como a
// descrição da porta que alguns LLDP anunciam.
func (p *planner) unidentified(device, iface string) bool {
	if iface == "" {
		return true
	}
	k := model.InterfaceKey(device, iface)
	_, inNB := p.nbIfs[k]
	return !p.ifPlan[k] && !inNB
}

// bundleCable é um cabo candidato a bundle: id 0 = criado nesta importação.
type bundleCable struct {
	key, bundle string
	id          int
}

// bundles agrupa num cable bundle "A ↔ B" os cabos entre o mesmo par de
// devices, quando há dois ou mais. Só entra o cabo sem bundle: um cabo já
// num bundle não muda de grupo (R5).
func (p *planner) bundles() {
	if p.unreadable(model.UnreadableBundles) {
		return
	}
	type pair struct{ a, b string }
	byPair := map[pair][]bundleCable{}
	add := func(a, b string, c bundleCable) {
		if a == b {
			return
		}
		if b < a {
			a, b = b, a
		}
		byPair[pair{a, b}] = append(byPair[pair{a, b}], c)
	}
	for _, l := range p.nb.Links {
		if !l.Wireless && l.Status == model.LinkConnected {
			add(l.A.Device, l.B.Device, bundleCable{key: nbLinkKey(l), id: l.NetBoxID, bundle: l.Bundle})
		}
	}
	for _, c := range p.newCables {
		add(c.a, c.b, bundleCable{key: c.key})
	}
	inScope := map[string]bool{} // na importação parcial, só os devices dela
	for _, n := range p.devName {
		inScope[n] = true
	}
	pairs := slices.SortedFunc(maps.Keys(byPair), func(x, y pair) int { return cmp.Or(cmp.Compare(x.a, y.a), cmp.Compare(x.b, y.b)) })
	for _, pr := range pairs {
		if p.partial && !inScope[pr.a] && !inScope[pr.b] {
			continue // um ciclo de um device não mexe em cabos de outros
		}
		list := byPair[pr]
		free := slices.ContainsFunc(list, func(c bundleCable) bool { return c.bundle == "" })
		if len(list) < 2 || !free {
			continue
		}
		name := pr.a + " ↔ " + pr.b
		if ref := model.RefKey(model.KindCableBundle, name); !p.has(model.KindCableBundle, name) && !p.created[ref] {
			p.change(SheetLinks, model.Change{Kind: model.KindCableBundle, Op: model.OpCreate, Key: name, Field: model.FieldName, To: name,
				Reason: fmt.Sprintf("%d cabos entre %s e %s", len(list), pr.a, pr.b)}, model.KindCable, name, "")
			p.created[ref] = true
		}
		for _, c := range list {
			if c.bundle != "" {
				continue
			}
			op := model.OpUpdate
			if c.id == 0 {
				op = model.OpCreate // junto com a criação do cabo
			}
			p.change(SheetLinks, model.Change{Kind: model.KindCable, Op: op, Key: c.key, ObjectID: c.id, Field: model.FieldBundle, To: name,
				Reason: "cabos entre o mesmo par de devices"}, model.KindCable, c.key, "")
		}
	}
}

// RetireLinks passa para decommissioning as conexões de keys
// (ConnectionKey) que continuam ausentes neste ciclo (Presence falso):
// ficaram sem ser vistas além de reconcile.link_absence_grace. Nada é
// apagado (R4); a retirada vai para a planilha de enlaces (R9).
func RetireLinks(res *Result, nb *model.Intended, keys []string) {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	for _, l := range nb.Links {
		ck := ConnectionKey(l)
		if present, tracked := res.Presence[ck]; !want[ck] || l.Status != model.LinkConnected || !tracked || present {
			continue
		}
		k := nbLinkKey(l)
		reason := "conexão não vista além de reconcile.link_absence_grace: retirada, não apagada (R4)"
		res.Plan.Changes = append(res.Plan.Changes, model.Change{Kind: connectionKind(l), Op: model.OpUpdate, Key: k, ObjectID: l.NetBoxID,
			Field: model.FieldStatus, From: model.LinkConnected, To: model.LinkDecommissioning, Reason: reason})
		res.Rows = append(res.Rows, Row{Sheet: SheetLinks, Object: k, Field: model.FieldStatus, NetBox: model.LinkConnected,
			Chosen: model.LinkDecommissioning, Reason: reason, Action: ActionUpdate})
	}
}
