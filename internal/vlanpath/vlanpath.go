package vlanpath

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

// Status de um caminho de VLAN (coluna status de vlan_paths).
type Status string

// Status possíveis, do mais grave para o menos grave.
const (
	StatusNoOrigin    Status = "no_origin"    // devices carregam a VLAN, mas nenhuma origem é conhecida
	StatusMultiOrigin Status = "multi_origin" // mais de um device é origem
	StatusBroken      Status = "broken"       // device que carrega a VLAN não é alcançado a partir da origem
	StatusPartial     Status = "partial"      // alguma ponta não informa as VLANs por SNMP
	StatusComplete    Status = "complete"
)

// Hop é um passo do caminho: Device é alcançado pela interface InIf, a
// partir da interface OutIf de From. Unverified: Device não informa as
// VLANs da porta (OLT, RB sem MIB) e o percurso para nele.
type Hop struct {
	Device     string `json:"device"`
	InIf       string `json:"in_if"`
	From       string `json:"from"`
	OutIf      string `json:"out_if"`
	Tagged     bool   `json:"tagged"`
	Unverified bool   `json:"unverified,omitempty"`
}

// Path é o caminho de uma VLAN a partir das origens.
type Path struct {
	VLAN    uint16             `json:"vlan"`
	Name    string             `json:"name,omitempty"`
	Status  Status             `json:"status"`
	Origins []model.VLANOrigin `json:"origins,omitempty"`
	Hops    []Hop              `json:"hops"`
	// Loop: há um laço entre os devices que carregam a VLAN (finding da M6.2).
	Loop bool `json:"loop,omitempty"`
	// Unreached: devices que carregam a VLAN e não são alcançados.
	Unreached []string `json:"unreached,omitempty"`
	// Reasons: por que o caminho é parcial.
	Reasons []string `json:"reasons,omitempty"`
}

// reVID tira o VID do nome de uma interface de VLAN (Vlanif10, vlan10,
// vlan.10) ou de uma subinterface (ether1.100, Eth-Trunk1.300).
var reVID = regexp.MustCompile(`(?i)^(?:vlan-?if\s*|vlan\s*\.?\s*)(\d+)$|^[^.\s]+\.(\d+)$`)

// VIDFromName devolve o VID de uma interface de VLAN pelo nome. Nome livre
// (vlan-clientes) não revela o VID por SNMP: a origem precisa ser declarada.
func VIDFromName(name string) (uint16, bool) {
	m := reVID.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(cmp.Or(m[1], m[2]))
	if err != nil || n < 1 || n > 4094 {
		return 0, false
	}
	return uint16(n), true // #nosec G115 -- 1..4094 conferido acima
}

// carry diz se a porta carrega a VLAN v, se a porta informa as VLANs
// (known) e se a VLAN passa com tag.
func carry(it *model.Interface, v uint16) (carries, known, tagged bool) {
	if it == nil {
		return false, false, false
	}
	native := it.NativeVLAN != nil && *it.NativeVLAN == v
	switch {
	case it.Mode == model.ModeTaggedAll:
		return true, true, !native
	case slices.Contains(it.TaggedVLANs, v):
		return true, true, true
	case native:
		return true, true, false
	case it.Mode == model.ModeAccess || it.Mode == model.ModeTagged || len(it.TaggedVLANs) > 0:
		// Só a PVID (NativeVLAN sem modo) não diz se a porta é trunk: o
		// resto das VLANs fica desconhecido.
		return false, true, false
	}
	return false, false, false
}

type graph struct {
	ifs   map[model.IfRef]*model.Interface
	links []model.Link
	// byDev: enlaces de cada device, com a ponta local primeiro.
	byDev map[string][]end
}

type end struct {
	local, remote model.IfRef
}

func newGraph(view *model.View) *graph {
	g := &graph{ifs: map[model.IfRef]*model.Interface{}, byDev: map[string][]end{}}
	for i := range view.Interfaces {
		it := &view.Interfaces[i]
		g.ifs[model.IfRef{Device: it.Device, Interface: it.Name}] = it
	}
	g.links = slices.Clone(view.Links)
	for _, l := range g.links {
		g.byDev[l.A.Device] = append(g.byDev[l.A.Device], end{l.A, l.B})
		g.byDev[l.B.Device] = append(g.byDev[l.B.Device], end{l.B, l.A})
	}
	for d := range g.byDev {
		slices.SortFunc(g.byDev[d], func(a, b end) int {
			return cmp.Or(cmp.Compare(a.local.Interface, b.local.Interface), cmp.Compare(a.remote.Device, b.remote.Device),
				cmp.Compare(a.remote.Interface, b.remote.Interface))
		})
	}
	return g
}

// Compute calcula o caminho de cada VLAN da visão a partir das origens:
// gateways observados (interface de VLAN com IP, VID pelo nome), as
// origens da visão e as declaradas na configuração. Só lê a visão; o
// resultado não depende da ordem dela (R3).
func Compute(view *model.View, declared []model.VLANOrigin) []Path {
	g := newGraph(view)
	origins := map[uint16][]model.VLANOrigin{}
	addOrigin := func(o model.VLANOrigin) {
		if !slices.Contains(origins[o.VLAN], o) {
			origins[o.VLAN] = append(origins[o.VLAN], o)
		}
	}
	for _, ip := range view.IPs {
		if ip.Interface == "" {
			continue
		}
		if v, ok := VIDFromName(ip.Interface); ok {
			addOrigin(model.VLANOrigin{VLAN: v, Device: ip.Device, Interface: ip.Interface, Kind: model.OriginGateway})
		}
	}
	for _, o := range view.Origins {
		addOrigin(o)
	}
	// Origem declarada: nome do device comparado como entre fontes
	// (normalize.DeviceKey) e interface no nome canônico da platform.
	byKey := map[string]model.Device{}
	for _, d := range view.Devices {
		byKey[normalize.DeviceKey(d.Name)] = d
	}
	missing := map[uint16][]string{}
	for _, o := range declared {
		d, ok := byKey[normalize.DeviceKey(o.Device)]
		if !ok {
			missing[o.VLAN] = append(missing[o.VLAN], fmt.Sprintf("origem declarada %s não está entre os devices observados", o.Device))
			continue
		}
		o.Device = d.Name
		if o.Interface != "" {
			o.Interface = normalize.CanonicalIfName(d.Platform, o.Interface)
		}
		addOrigin(o)
	}

	names := map[uint16]string{}
	vlans := map[uint16]bool{}
	for _, v := range view.VLANs {
		vlans[v.ID] = true
		if v.Name != "" && (names[v.ID] == "" || v.Name < names[v.ID]) {
			names[v.ID] = v.Name
		}
	}
	// Devices que carregam cada VLAN em alguma porta.
	carriers := map[uint16]map[string]bool{}
	for _, it := range view.Interfaces {
		set := slices.Clone(it.TaggedVLANs)
		if it.NativeVLAN != nil {
			set = append(set, *it.NativeVLAN)
		}
		for _, v := range set {
			if carriers[v] == nil {
				carriers[v] = map[string]bool{}
			}
			carriers[v][it.Device] = true
			vlans[v] = true
		}
	}
	for v := range origins {
		vlans[v] = true
	}

	out := make([]Path, 0, len(vlans))
	for _, v := range slices.Sorted(maps.Keys(vlans)) {
		p := g.walk(v, names[v], origins[v], carriers[v])
		if m := missing[v]; len(m) > 0 {
			slices.Sort(m)
			p.Reasons = append(slices.Compact(m), p.Reasons...)
			if p.Status == StatusComplete {
				p.Status = StatusPartial
			}
		}
		out = append(out, p)
	}
	return out
}

// walk percorre em largura, a partir dos devices de origem, os enlaces
// que carregam a VLAN. Uma porta local que não informa as VLANs não
// interrompe o enlace se a ponta remota confirma a VLAN; se a ponta remota
// não informa, o device dela entra como passo não verificado e o percurso
// para nele. Os dois casos deixam o caminho partial.
func (g *graph) walk(v uint16, name string, origins []model.VLANOrigin, carriers map[string]bool) Path {
	slices.SortFunc(origins, func(a, b model.VLANOrigin) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Interface, b.Interface), cmp.Compare(a.Kind, b.Kind))
	})
	p := Path{VLAN: v, Name: name, Origins: origins, Hops: []Hop{}}
	// root: a origem de onde o device foi alcançado; parent: o device
	// anterior. Um enlace entre dois devices já alcançados a partir da
	// mesma origem, que não seja o da árvore, fecha um laço.
	parent := map[string]string{}
	root := map[string]string{}
	var queue []string
	for _, o := range origins {
		if _, ok := root[o.Device]; !ok {
			root[o.Device] = o.Device
			queue = append(queue, o.Device)
		}
	}
	originDevs := len(queue)
	type reason struct {
		device string // passo não verificado até device; some se ele for alcançado
		text   string
	}
	var reasons []reason
	unverified := map[string]bool{}
	seenUnverified := map[string]bool{}
	for len(queue) > 0 {
		dev := queue[0]
		queue = queue[1:]
		for _, e := range g.byDev[dev] {
			lc, lknown, ltagged := carry(g.ifs[e.local], v)
			rc, rknown, rtagged := carry(g.ifs[e.remote], v)
			if (lknown && !lc) || (rknown && !rc) {
				// Uma ponta informa as VLANs e não tem esta: não passa
				// (VLAN não permitida, finding da M6.2).
				continue
			}
			tagged := ltagged
			if !lknown {
				tagged = rtagged
			}
			if !rknown {
				if _, ok := root[e.remote.Device]; ok {
					continue
				}
				key := e.remote.Device + "|" + e.remote.Interface
				if !seenUnverified[key] {
					seenUnverified[key] = true
					unverified[e.remote.Device] = true
					reasons = append(reasons, reason{e.remote.Device, fmt.Sprintf("%s não informa as VLANs da porta por SNMP (vindo de %s|%s)", key, e.local.Device, e.local.Interface)})
					p.Hops = append(p.Hops, Hop{Device: e.remote.Device, InIf: e.remote.Interface, From: dev, OutIf: e.local.Interface, Tagged: tagged, Unverified: true})
				}
				continue
			}
			if r, ok := root[e.remote.Device]; ok {
				if r == root[dev] && parent[dev] != e.remote.Device && parent[e.remote.Device] != dev {
					p.Loop = true
				}
				continue
			}
			if !lknown {
				reasons = append(reasons, reason{"", fmt.Sprintf("%s|%s não informa as VLANs da porta por SNMP (a VLAN confirmada só por %s|%s)", e.local.Device, e.local.Interface, e.remote.Device, e.remote.Interface)})
			}
			root[e.remote.Device] = root[dev]
			parent[e.remote.Device] = dev
			p.Hops = append(p.Hops, Hop{Device: e.remote.Device, InIf: e.remote.Interface, From: dev, OutIf: e.local.Interface, Tagged: tagged})
			queue = append(queue, e.remote.Device)
		}
	}
	// Um device alcançado depois por um enlace confirmado deixa de ser
	// passo não verificado.
	p.Hops = slices.DeleteFunc(p.Hops, func(h Hop) bool {
		_, reached := root[h.Device]
		return h.Unverified && reached
	})
	for _, r := range reasons {
		if _, reached := root[r.device]; r.device != "" && reached {
			continue
		}
		p.Reasons = append(p.Reasons, r.text)
	}
	for _, d := range slices.Sorted(maps.Keys(carriers)) {
		_, reached := root[d]
		if !reached && !unverified[d] {
			p.Unreached = append(p.Unreached, d)
		}
	}
	switch {
	case originDevs == 0:
		p.Status = StatusNoOrigin
	case originDevs > 1:
		p.Status = StatusMultiOrigin
	case len(p.Unreached) > 0:
		p.Status = StatusBroken
	case len(p.Reasons) > 0:
		p.Status = StatusPartial
	default:
		p.Status = StatusComplete
	}
	return p
}

// DecodeStored remonta um Path lido de vlan_paths: detail traz o caminho e
// hops, os passos (gravados à parte pelo ReplaceVLANPaths).
func DecodeStored(hops, detail []byte) (Path, error) {
	var p Path
	if err := json.Unmarshal(detail, &p); err != nil {
		return p, fmt.Errorf("detalhe do caminho: %w", err)
	}
	p.Hops = []Hop{}
	if len(hops) > 0 {
		if err := json.Unmarshal(hops, &p.Hops); err != nil {
			return p, fmt.Errorf("passos do caminho: %w", err)
		}
	}
	return p, nil
}
