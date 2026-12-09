package vlanpath

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Tipos de finding de VLAN detectáveis por SNMP (M6.2).
const (
	KindNotAllowed     = "vlan_not_allowed"     // um lado do enlace carrega a VLAN, o outro informa as VLANs e não tem esta
	KindNativeMismatch = "vlan_native_mismatch" // as duas pontas informam VLAN nativa diferente
	KindNoOrigin       = "vlan_no_origin"       // VLAN que passa por enlace, sem origem conhecida
	KindMultiOrigin    = "vlan_multi_origin"    // mais de um device é origem
	KindLoop           = "vlan_loop"            // os devices da VLAN formam um laço
)

// Kinds são todos os tipos de finding de VLAN, para fechar os que sumiram.
var Kinds = []string{KindNotAllowed, KindNativeMismatch, KindNoOrigin, KindMultiOrigin, KindLoop}

// FindingOrigin vai em detail.origem dos findings de VLAN: só esses são
// fechados pelo ciclo quando somem.
const FindingOrigin = "vlanpath"

// Severidades (coluna severity de findings).
const (
	SeverityInfo    = "info"
	SeverityWarning = "warning"
)

// Finding é uma inconsistência de VLAN.
type Finding struct {
	Kind      string
	Severity  string
	ObjectKey string
	Detail    FindingDetail
}

// FindingDetail é o detail (jsonb) do finding.
type FindingDetail struct {
	Origem  string       `json:"origem"`
	VLAN    uint16       `json:"vlan,omitempty"`
	A       *model.IfRef `json:"a,omitempty"`
	B       *model.IfRef `json:"b,omitempty"`
	NativeA uint16       `json:"nativa_a,omitempty"`
	NativeB uint16       `json:"nativa_b,omitempty"`
	Devices []string     `json:"devices,omitempty"`
	// Total: quantos devices havia quando Devices foi cortada em maxDevices.
	Total int    `json:"total,omitempty"`
	Texto string `json:"texto"`
}

// maxDevices limita a lista de devices no detail (VLAN 1 pode passar pela
// rede inteira).
const maxDevices = 20

func capDevices(d *FindingDetail) {
	if len(d.Devices) > maxDevices {
		d.Total = len(d.Devices)
		d.Devices = d.Devices[:maxDevices]
	}
}

func refKey(r model.IfRef) string { return r.Device + "|" + r.Interface }

// orderedEnds devolve as pontas do enlace numa ordem fixa, para a chave do
// finding não depender do lado que a fonte informou primeiro.
func orderedEnds(l model.Link) (model.IfRef, model.IfRef) {
	if refKey(l.B) < refKey(l.A) {
		return l.B, l.A
	}
	return l.A, l.B
}

// portVLANs são as VLANs que a porta informa (tagged e nativa). Porta só
// com a PVID (sem modo nem lista de tagged) não diz que VLANs carrega: não
// entra na conferência de VLAN não permitida.
func portVLANs(it *model.Interface) []uint16 {
	if it == nil {
		return nil
	}
	if _, known, _ := carry(it, 0); !known {
		return nil
	}
	set := slices.Clone(it.TaggedVLANs)
	if it.NativeVLAN != nil {
		set = append(set, *it.NativeVLAN)
	}
	slices.Sort(set)
	return slices.Compact(set)
}

// Findings devolve as inconsistências de VLAN da visão e dos caminhos já
// calculados (Compute). Os enlaces são conferidos todos, não só os
// alcançados a partir de uma origem. Resultado ordenado por tipo e chave.
func Findings(view *model.View, paths []Path) []Finding {
	g := newGraph(view)
	out := map[string]Finding{}
	add := func(f Finding) {
		f.Detail.Origem = FindingOrigin
		capDevices(&f.Detail)
		out[f.Kind+"\x00"+f.ObjectKey] = f
	}
	// crosses: VLANs que passam por algum enlace (uma ponta carrega e a
	// outra carrega ou não informa).
	crosses := map[uint16]bool{}
	for _, l := range g.links {
		a, b := orderedEnds(l)
		ia, ib := g.ifs[a], g.ifs[b]
		linkKey := refKey(a) + "|" + refKey(b)
		for _, side := range [][2]model.IfRef{{a, b}, {b, a}} {
			local, remote := g.ifs[side[0]], g.ifs[side[1]]
			for _, v := range portVLANs(local) {
				rc, rknown, _ := carry(remote, v)
				if rc || !rknown {
					crosses[v] = true
					continue
				}
				add(Finding{
					Kind: KindNotAllowed, Severity: SeverityWarning,
					ObjectKey: fmt.Sprintf("vlan:%d|%s", v, linkKey),
					Detail: FindingDetail{VLAN: v, A: new(a), B: new(b),
						Texto: fmt.Sprintf("VLAN %d passa por %s e não é permitida em %s", v, refKey(side[0]), refKey(side[1]))},
				})
			}
		}
		if ia != nil && ib != nil && ia.NativeVLAN != nil && ib.NativeVLAN != nil && *ia.NativeVLAN != *ib.NativeVLAN {
			add(Finding{
				Kind: KindNativeMismatch, Severity: SeverityWarning, ObjectKey: linkKey,
				Detail: FindingDetail{A: new(a), B: new(b), NativeA: *ia.NativeVLAN, NativeB: *ib.NativeVLAN,
					Texto: fmt.Sprintf("VLAN nativa %d em %s e %d em %s", *ia.NativeVLAN, refKey(a), *ib.NativeVLAN, refKey(b))},
			})
		}
	}
	for _, p := range paths {
		key := fmt.Sprintf("vlan:%d", p.VLAN)
		switch p.Status {
		case StatusNoOrigin:
			if crosses[p.VLAN] {
				add(Finding{Kind: KindNoOrigin, Severity: SeverityInfo, ObjectKey: key,
					Detail: FindingDetail{VLAN: p.VLAN, Devices: p.Unreached,
						Texto: fmt.Sprintf("VLAN %d passa por enlaces e não tem origem conhecida (gateway observado ou vlanpath.origins)", p.VLAN)}})
			}
		case StatusMultiOrigin:
			devs := originDevices(p.Origins)
			add(Finding{Kind: KindMultiOrigin, Severity: SeverityWarning, ObjectKey: key,
				Detail: FindingDetail{VLAN: p.VLAN, Devices: devs,
					Texto: fmt.Sprintf("VLAN %d tem origem em mais de um device: %s", p.VLAN, strings.Join(devs, ", "))}})
		}
		if p.Loop {
			add(Finding{Kind: KindLoop, Severity: SeverityInfo, ObjectKey: key,
				Detail: FindingDetail{VLAN: p.VLAN, Devices: pathDevices(p),
					Texto: fmt.Sprintf("os devices da VLAN %d formam um laço (normal em anel com STP)", p.VLAN)}})
		}
	}
	res := make([]Finding, 0, len(out))
	for _, f := range out {
		res = append(res, f)
	}
	slices.SortFunc(res, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ObjectKey, b.ObjectKey))
	})
	return res
}

func originDevices(os []model.VLANOrigin) []string {
	devs := make([]string, 0, len(os))
	for _, o := range os {
		devs = append(devs, o.Device)
	}
	slices.Sort(devs)
	return slices.Compact(devs)
}

// pathDevices são as origens e os devices alcançados do caminho.
func pathDevices(p Path) []string {
	devs := originDevices(p.Origins)
	for _, h := range p.Hops {
		devs = append(devs, h.Device)
	}
	slices.Sort(devs)
	return slices.Compact(devs)
}
