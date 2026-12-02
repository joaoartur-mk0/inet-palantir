// Package topology monta a foto da topologia física de cada ciclo e o mapa
// de um POP (tarefa M4.4): cabos do NetBox, enlaces observados (LLDP, CDP,
// MNDP) e o estado das portas. Só lê; nada é gravado nas ferramentas.
package topology

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Device é um device do NetBox no mapa.
type Device struct {
	Name     string `json:"name"`
	Site     string `json:"site,omitempty"`
	Role     string `json:"role,omitempty"`
	Platform string `json:"platform,omitempty"`
	Status   string `json:"status,omitempty"`
	NetBoxID int    `json:"netbox_id,omitempty"`
}

// End é uma ponta de enlace, com o nome do device no NetBox.
type End struct {
	Device    string `json:"device"`
	Interface string `json:"interface"`
}

// Link junta o cabo do NetBox e o enlace observado entre duas portas.
type Link struct {
	A         End    `json:"a"`
	B         End    `json:"b"`
	Cable     bool   `json:"cable,omitempty"`
	CableID   int    `json:"cable_id,omitempty"`
	Observed  bool   `json:"observed,omitempty"`
	BothSides bool   `json:"both_sides,omitempty"`
	Source    string `json:"source,omitempty"`
	// Wireless: wireless link do NetBox em vez de cabo; Retired: conexão
	// em decommissioning (retirada, M4.7).
	Wireless bool `json:"wireless,omitempty"`
	Retired  bool `json:"retired,omitempty"`
}

// Port é o estado observado de uma porta (nil: a fonte não informa).
type Port struct {
	OperUp  *bool `json:"oper_up,omitempty"`
	AdminUp *bool `json:"admin_up,omitempty"`
}

// Snapshot é a foto da topologia de um ciclo.
type Snapshot struct {
	TakenAt time.Time       `json:"taken_at"`
	Devices []Device        `json:"devices"`
	Links   []Link          `json:"links"`
	Ports   map[string]Port `json:"ports,omitempty"` // model.InterfaceKey com nomes do NetBox
}

func linkKey(a, b End) (string, End, End) {
	ka, kb := model.InterfaceKey(a.Device, a.Interface), model.InterfaceKey(b.Device, b.Interface)
	if kb < ka {
		return kb + "~" + ka, b, a
	}
	return ka + "~" + kb, a, b
}

// Build monta a foto: devices e cabos do NetBox (nb), enlaces e estado das
// portas observados (view). names leva o nome do device na visão ao nome
// no NetBox (importer.Result.Devices); enlace de device fora do NetBox não
// entra. applied são as mudanças gravadas no NetBox neste ciclo (apply):
// os devices e cabos criados entram já, sem esperar a próxima leitura.
func Build(view *model.View, nb *model.Intended, names map[string]string, applied []model.Change, at time.Time) Snapshot {
	s := Snapshot{TakenAt: at, Ports: map[string]Port{}}
	known := map[string]bool{}
	for _, d := range nb.Devices {
		known[d.Name] = true
		s.Devices = append(s.Devices, Device{Name: d.Name, Site: d.Site, Role: d.Role, Platform: d.Platform, Status: d.Status, NetBoxID: d.IDs.NetBox})
	}
	s.Devices = append(s.Devices, createdDevices(applied, nb.Catalog, known)...)
	links := map[string]*Link{}
	var order []string
	add := func(a, b End) *Link {
		k, x, y := linkKey(a, b)
		if l, ok := links[k]; ok {
			return l
		}
		l := &Link{A: x, B: y}
		links[k] = l
		order = append(order, k)
		return l
	}
	for _, c := range nb.Links {
		l := add(End(c.A), End(c.B))
		l.Cable, l.CableID = true, c.NetBoxID
		l.Wireless = c.Wireless
		l.Retired = c.Status == model.LinkDecommissioning
		l.Source = cmp.Or(l.Source, string(c.Source))
	}
	for _, c := range applied {
		if c.Kind != model.KindCable && c.Kind != model.KindWirelessLink {
			continue
		}
		a, b, ok := cableEnds(c.Key)
		if !ok {
			continue
		}
		switch {
		case c.Op == model.OpCreate:
			l := add(a, b)
			l.Cable, l.Wireless = true, c.Kind == model.KindWirelessLink
		case c.Field == model.FieldStatus:
			add(a, b).Retired = c.To == model.LinkDecommissioning
		}
	}
	inNB := func(view string) (string, bool) {
		n, ok := names[view]
		return n, ok && n != ""
	}
	for _, o := range view.Links {
		da, okA := inNB(o.A.Device)
		db, okB := inNB(o.B.Device)
		if !okA || !okB {
			continue
		}
		l := add(End{da, o.A.Interface}, End{db, o.B.Interface})
		l.Observed = true
		l.BothSides = l.BothSides || o.BothSides
		if !l.Cable || l.Source == "" {
			l.Source = cmp.Or(string(o.Source), l.Source)
		}
	}
	ends := map[string]bool{}
	for _, k := range order {
		l := links[k]
		s.Links = append(s.Links, *l)
		ends[model.InterfaceKey(l.A.Device, l.A.Interface)] = true
		ends[model.InterfaceKey(l.B.Device, l.B.Interface)] = true
	}
	for _, i := range view.Interfaces {
		n, ok := inNB(i.Device)
		if !ok {
			continue
		}
		if k := model.InterfaceKey(n, i.Name); ends[k] && (i.OperUp != nil || i.AdminUp != nil) {
			s.Ports[k] = Port{OperUp: i.OperUp, AdminUp: i.AdminUp}
		}
	}
	return s
}

// cableEnds lê as pontas da chave de um cabo planejado
// ("DEV|if~DEV|if", a do importer).
func cableEnds(key string) (End, End, bool) {
	a, b, ok := strings.Cut(key, "~")
	if !ok {
		return End{}, End{}, false
	}
	end := func(k string) (End, bool) {
		d, i, ok := strings.Cut(k, "|")
		return End{d, i}, ok && d != "" && i != ""
	}
	ea, okA := end(a)
	eb, okB := end(b)
	return ea, eb, okA && okB
}

// createdDevices são os devices criados no ciclo, com o site e a role
// gravados (o site pelo nome, como vem do NetBox).
func createdDevices(applied []model.Change, cat model.Catalog, known map[string]bool) []Device {
	siteName := map[string]string{}
	for _, st := range cat.Sites {
		siteName[st.Slug] = st.Name
	}
	byName := map[string]*Device{}
	var order []string
	for _, c := range applied {
		if c.Kind != model.KindDevice || c.Op != model.OpCreate || known[c.Key] {
			continue
		}
		d, ok := byName[c.Key]
		if !ok {
			d = &Device{Name: c.Key}
			byName[c.Key] = d
			order = append(order, c.Key)
		}
		switch c.Field {
		case model.FieldSite:
			d.Site = cmp.Or(siteName[c.To], c.To)
		case model.FieldRole:
			d.Role = c.To
		}
	}
	out := make([]Device, 0, len(order))
	for _, n := range order {
		out = append(out, *byName[n])
	}
	return out
}

// Estados de uma aresta do mapa.
const (
	StateOK       = "ok"         // cabo e enlace visto pelas duas pontas
	StateNoLink   = "sem-enlace" // cabo no NetBox, nenhuma fonte vê o enlace
	StatePortDown = "porta-down" // uma das portas está down
	StateNoCable  = "sem-cabo"   // enlace observado sem cabo no NetBox
	StateDoubt    = "duvida"     // enlace visto por um lado só
	StateRetired  = "retirado"   // conexão em decommissioning no NetBox (M4.7)
)

// Node é um device no mapa; Foreign: de outro POP, vizinho de um do POP.
type Node struct {
	ID       string `json:"id"`
	Site     string `json:"site,omitempty"`
	Role     string `json:"role,omitempty"`
	Platform string `json:"platform,omitempty"`
	Foreign  bool   `json:"foreign,omitempty"`
}

// Edge é um enlace no mapa.
type Edge struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Target  string `json:"target"`
	AIf     string `json:"a_if"`
	BIf     string `json:"b_if"`
	State   string `json:"state"`
	Origin  string `json:"origin,omitempty"`
	CableID int    `json:"cable_id,omitempty"`
	// Wireless: wireless link (CableID é o id dele no NetBox).
	Wireless bool `json:"wireless,omitempty"`
}

// Map é o mapa de um POP.
type Map struct {
	Site    string    `json:"site"`
	TakenAt time.Time `json:"taken_at"`
	Sites   []string  `json:"sites"`
	Nodes   []Node    `json:"nodes"`
	Edges   []Edge    `json:"edges"`
}

func state(l Link, ports map[string]Port) string {
	if l.Retired {
		return StateRetired
	}
	for _, e := range []End{l.A, l.B} {
		if p, ok := ports[model.InterfaceKey(e.Device, e.Interface)]; ok && p.OperUp != nil && !*p.OperUp {
			return StatePortDown
		}
	}
	switch {
	case l.Observed && !l.BothSides:
		return StateDoubt
	case l.Cable && l.Observed:
		return StateOK
	case l.Cable:
		return StateNoLink
	default:
		return StateNoCable
	}
}

// BuildMap monta o mapa de um site: os devices dele, os enlaces que tocam
// um deles e, como vizinhos, os devices de outros sites na outra ponta.
func BuildMap(s Snapshot, site string) Map {
	m := Map{Site: site, TakenAt: s.TakenAt, Sites: []string{}, Nodes: []Node{}, Edges: []Edge{}}
	bySite := map[string]Device{}
	sites := map[string]bool{}
	for _, d := range s.Devices {
		bySite[d.Name] = d
		if d.Site != "" {
			sites[d.Site] = true
		}
	}
	for st := range sites {
		m.Sites = append(m.Sites, st)
	}
	slices.Sort(m.Sites)
	seen := map[string]bool{}
	node := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		d := bySite[name]
		m.Nodes = append(m.Nodes, Node{ID: name, Site: d.Site, Role: d.Role, Platform: d.Platform, Foreign: d.Site != site})
	}
	for _, d := range s.Devices {
		if d.Site == site {
			node(d.Name)
		}
	}
	for _, l := range s.Links {
		a, b := l.A, l.B
		da, okA := bySite[a.Device]
		db, okB := bySite[b.Device]
		if !okA || !okB || (da.Site != site && db.Site != site) {
			continue
		}
		node(a.Device)
		node(b.Device)
		m.Edges = append(m.Edges, Edge{
			ID: model.InterfaceKey(a.Device, a.Interface) + "~" + model.InterfaceKey(b.Device, b.Interface), Source: a.Device, Target: b.Device,
			AIf: a.Interface, BIf: b.Interface, State: state(l, s.Ports), Origin: l.Source, CableID: l.CableID, Wireless: l.Wireless,
		})
	}
	return m
}
