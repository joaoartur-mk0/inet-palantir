// Package topology monta a foto da topologia física de cada ciclo e o mapa
// de um POP (tarefa M4.4): cabos do NetBox, enlaces observados (LLDP, CDP,
// MNDP) e o estado das portas. Só lê; nada é gravado nas ferramentas.
package topology

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

// Device é um device do NetBox no mapa.
type Device struct {
	Name     string `json:"name"`
	Site     string `json:"site,omitempty"`
	Role     string `json:"role,omitempty"`
	Platform string `json:"platform,omitempty"`
	Status   string `json:"status,omitempty"`
	NetBoxID int    `json:"netbox_id,omitempty"`
	// Detalhe para o painel do portal (fotos antigas não têm): IP de
	// gerência, modelo e fabricante do NetBox (o observado quando o NetBox
	// não informa), MAC do chassi, VLANs e interfaces observadas.
	IP     string    `json:"ip,omitempty"`
	MAC    string    `json:"mac,omitempty"`
	Vendor string    `json:"vendor,omitempty"`
	Model  string    `json:"model,omitempty"`
	VLANs  []VLANRef `json:"vlans,omitempty"`
	// AllVLANs: sem tabela de VLANs do device, alguma porta aceita todas
	// (tagged-all); VLANs lista só as que as portas citam.
	AllVLANs   bool        `json:"all_vlans,omitempty"`
	Interfaces []Interface `json:"interfaces,omitempty"`
}

// VLANRef é uma VLAN do device (VID e, quando o device informa, o nome).
type VLANRef struct {
	ID   uint16 `json:"id"`
	Name string `json:"name,omitempty"`
}

// Interface é uma porta observada do device, com o nome canônico da visão
// mesclada (pode diferir do nome da interface no NetBox).
type Interface struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Type        string         `json:"type,omitempty"`
	AdminUp     *bool          `json:"admin_up,omitempty"`
	OperUp      *bool          `json:"oper_up,omitempty"`
	SpeedMbps   int64          `json:"speed_mbps,omitempty"`
	MAC         string         `json:"mac,omitempty"`
	Mode        model.PortMode `json:"mode,omitempty"`
	Native      *uint16        `json:"native,omitempty"`
	Tagged      []uint16       `json:"tagged,omitempty"`
	Parent      string         `json:"parent,omitempty"`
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

// Port é o estado observado de uma porta (nil: a fonte não informa) e, desde
// a M6.3, as VLANs dela (modo, nativa e tagged). Fotos antigas não têm as
// VLANs: o mapa só não as mostra.
type Port struct {
	OperUp  *bool          `json:"oper_up,omitempty"`
	AdminUp *bool          `json:"admin_up,omitempty"`
	Mode    model.PortMode `json:"mode,omitempty"`
	Native  *uint16        `json:"native,omitempty"`
	Tagged  []uint16       `json:"tagged,omitempty"`
}

// hasVLANs diz se a porta informa as VLANs que carrega (como o vlanpath:
// só a PVID, sem modo nem tagged, não diz).
func (p Port) hasVLANs() bool {
	return p.Mode == model.ModeAccess || p.Mode == model.ModeTagged || p.Mode == model.ModeTaggedAll || len(p.Tagged) > 0
}

// portVLANs é o que uma ponta diz das VLANs, com as regras do
// vlanpath.carry: set são as VLANs que a porta carrega com certeza; all,
// tagged-all; complete, as fora de set com certeza não passam. Só a PVID
// (nativa sem modo) carrega a nativa, mas o resto fica desconhecido.
type portVLANs struct {
	set           []uint16
	all, complete bool
}

func (p Port) vlanInfo(ok bool) portVLANs {
	if !ok {
		return portVLANs{}
	}
	if p.Mode == model.ModeTaggedAll {
		return portVLANs{all: true, complete: true}
	}
	set := slices.Clone(p.Tagged)
	if p.Native != nil {
		set = append(set, *p.Native)
	}
	slices.Sort(set)
	return portVLANs{set: slices.Compact(set), complete: p.hasVLANs()}
}

func (v portVLANs) has(id uint16) bool {
	_, found := slices.BinarySearch(v.set, id)
	return v.all || found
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
		dev := Device{Name: d.Name, Site: d.Site, Role: d.Role, Platform: d.Platform, Status: d.Status, NetBoxID: d.IDs.NetBox,
			Vendor: d.Vendor, Model: d.Model}
		if d.MgmtIP.IsValid() {
			dev.IP = d.MgmtIP.String()
		}
		s.Devices = append(s.Devices, dev)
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
	ifTypes := map[string]string{} // InterfaceKey com o nome do NetBox -> tipo IF-MIB
	for _, i := range view.Interfaces {
		if n, ok := inNB(i.Device); ok {
			ifTypes[model.InterfaceKey(n, i.Name)] = i.Type
		}
	}
	virtual := func(e End) bool {
		return normalize.VirtualInterface(ifTypes[model.InterfaceKey(e.Device, e.Interface)], e.Interface)
	}
	for _, o := range view.Links {
		da, okA := inNB(o.A.Device)
		db, okB := inNB(o.B.Device)
		if !okA || !okB {
			continue
		}
		if virtual(End{da, o.A.Interface}) || virtual(End{db, o.B.Interface}) {
			continue // VLAN, VPLS, túnel: vizinho no domínio L2, não ligação física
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
		k := model.InterfaceKey(n, i.Name)
		if !ends[k] {
			continue
		}
		p := Port{OperUp: i.OperUp, AdminUp: i.AdminUp, Mode: i.Mode, Native: i.NativeVLAN, Tagged: slices.Clone(i.TaggedVLANs)}
		if p.OperUp != nil || p.AdminUp != nil || p.hasVLANs() || p.Native != nil {
			s.Ports[k] = p
		}
	}
	addDetails(s.Devices, view, inNB)
	return s
}

// addDetails completa os devices da foto com o que foi observado: MAC do
// chassi, IP, modelo e fabricante quando o NetBox não os tem, VLANs e
// interfaces. inNB leva o nome na visão ao nome no NetBox.
func addDetails(devs []Device, view *model.View, inNB func(string) (string, bool)) {
	idx := map[string]int{}
	for i, d := range devs {
		idx[d.Name] = i
	}
	at := func(viewName string) (*Device, bool) {
		n, ok := inNB(viewName)
		if !ok {
			return nil, false
		}
		i, ok := idx[n]
		if !ok {
			return nil, false
		}
		return &devs[i], true
	}
	for _, o := range view.Devices {
		d, ok := at(o.Name)
		if !ok {
			continue
		}
		d.MAC = cmp.Or(d.MAC, o.MAC)
		d.Vendor = cmp.Or(d.Vendor, o.Vendor)
		d.Model = cmp.Or(d.Model, o.Model)
		if d.IP == "" && o.MgmtIP.IsValid() {
			d.IP = o.MgmtIP.String()
		}
	}
	// Dois nomes da visão podem levar ao mesmo device do NetBox: a porta
	// entra uma vez só.
	seen := map[string]bool{}
	for _, i := range view.Interfaces {
		d, ok := at(i.Device)
		if !ok || seen[d.Name+"\x00"+i.Name] {
			continue
		}
		seen[d.Name+"\x00"+i.Name] = true
		d.Interfaces = append(d.Interfaces, Interface{Name: i.Name, Description: i.Description, Type: i.Type,
			AdminUp: i.AdminUp, OperUp: i.OperUp, SpeedMbps: i.SpeedMbps, MAC: i.MAC, Mode: i.Mode,
			Native: i.NativeVLAN, Tagged: slices.Clone(i.TaggedVLANs), Parent: i.Parent})
	}
	vlans := map[string]map[uint16]string{}
	for _, v := range view.VLANs {
		d, ok := at(v.Device)
		if !ok {
			continue
		}
		if vlans[d.Name] == nil {
			vlans[d.Name] = map[uint16]string{}
		}
		vlans[d.Name][v.ID] = cmp.Or(vlans[d.Name][v.ID], v.Name)
	}
	for i := range devs {
		d := &devs[i]
		slices.SortFunc(d.Interfaces, func(a, b Interface) int { return naturalCmp(a.Name, b.Name) })
		set := vlans[d.Name]
		if set == nil {
			// Sem tabela de VLANs do device: as que as portas carregam.
			set = map[uint16]string{}
			for _, p := range d.Interfaces {
				if p.Mode == model.ModeTaggedAll {
					d.AllVLANs = true
				}
				if p.Native != nil {
					set[*p.Native] = ""
				}
				for _, t := range p.Tagged {
					set[t] = ""
				}
			}
		}
		for id, name := range set {
			d.VLANs = append(d.VLANs, VLANRef{ID: id, Name: name})
		}
		slices.SortFunc(d.VLANs, func(a, b VLANRef) int { return cmp.Compare(a.ID, b.ID) })
	}
}

// naturalCmp ordena nomes de interface com os números pelo valor
// (ether2 antes de ether10, 0/0/2 antes de 0/0/10).
func naturalCmp(a, b string) int {
	for a != "" && b != "" {
		da, db := isDigit(a[0]), isDigit(b[0])
		if da && db {
			na, ra := splitNum(a)
			nb, rb := splitNum(b)
			if c := cmp.Compare(len(strings.TrimLeft(na, "0")), len(strings.TrimLeft(nb, "0"))); c != 0 {
				return c
			}
			if c := strings.Compare(strings.TrimLeft(na, "0"), strings.TrimLeft(nb, "0")); c != 0 {
				return c
			}
			a, b = ra, rb
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func splitNum(s string) (string, string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return s[:i], s[i:]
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
	IP       string `json:"ip,omitempty"`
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
	// VLANs do enlace (M6.3), com as regras do vlanpath.carry. VLANs:
	// carregadas pelas duas pontas; VLANsOneSide: carregadas por uma ponta,
	// com a outra sem dado. AllVLANs: as duas são tagged-all;
	// AllVLANsOneSide: uma é tagged-all e a outra não diz as VLANs.
	// VLANsComplete: as VLANs fora das listas com certeza não passam (sem
	// ele, não se sabe).
	VLANs           []uint16 `json:"vlans,omitempty"`
	VLANsOneSide    []uint16 `json:"vlans_one_side,omitempty"`
	AllVLANs        bool     `json:"all_vlans,omitempty"`
	AllVLANsOneSide bool     `json:"all_vlans_one_side,omitempty"`
	VLANsComplete   bool     `json:"vlans_complete,omitempty"`
}

// edgeVLANs preenche as VLANs de e a partir das portas das pontas.
func edgeVLANs(e *Edge, a, b Port, okA, okB bool) {
	pa, pb := a.vlanInfo(okA), b.vlanInfo(okB)
	switch {
	case pa.all && pb.all:
		e.AllVLANs, e.VLANsComplete = true, true
		return
	case pa.all || pb.all:
		other := pb
		if pb.all {
			other = pa
		}
		e.VLANs = other.set
		e.VLANsComplete = other.complete
		e.AllVLANsOneSide = !other.complete
		return
	}
	union := append(slices.Clone(pa.set), pb.set...)
	slices.Sort(union)
	for _, v := range slices.Compact(union) {
		inA, inB := pa.has(v), pb.has(v)
		switch {
		case inA && inB:
			e.VLANs = append(e.VLANs, v)
		case inA && !pb.complete, inB && !pa.complete:
			e.VLANsOneSide = append(e.VLANsOneSide, v)
		}
	}
	e.VLANsComplete = pa.complete || pb.complete
}

// AllSites pede o mapa de todos os POPs (BuildMap).
const AllSites = "*"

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
	case l.Cable && l.Observed:
		return StateOK // o cabo documentado confirma o lado que viu o vizinho
	case l.Observed && !l.BothSides:
		return StateDoubt
	case l.Cable:
		return StateNoLink
	default:
		return StateNoCable
	}
}

// BuildMap monta o mapa de um site: os devices dele, os enlaces que tocam
// um deles e, como vizinhos, os devices de outros sites na outra ponta.
// Com AllSites, todos os devices e enlaces da foto.
func BuildMap(s Snapshot, site string) Map {
	all := site == AllSites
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
		m.Nodes = append(m.Nodes, Node{ID: name, IP: d.IP, Site: d.Site, Role: d.Role, Platform: d.Platform, Foreign: !all && d.Site != site})
	}
	for _, d := range s.Devices {
		if all || d.Site == site {
			node(d.Name)
		}
	}
	for _, l := range s.Links {
		a, b := l.A, l.B
		da, okA := bySite[a.Device]
		db, okB := bySite[b.Device]
		if !okA || !okB || (!all && da.Site != site && db.Site != site) {
			continue
		}
		node(a.Device)
		node(b.Device)
		pa, hasA := s.Ports[model.InterfaceKey(a.Device, a.Interface)]
		pb, hasB := s.Ports[model.InterfaceKey(b.Device, b.Interface)]
		e := Edge{
			ID: model.InterfaceKey(a.Device, a.Interface) + "~" + model.InterfaceKey(b.Device, b.Interface), Source: a.Device, Target: b.Device,
			AIf: a.Interface, BIf: b.Interface, State: state(l, s.Ports), Origin: l.Source, CableID: l.CableID, Wireless: l.Wireless,
		}
		edgeVLANs(&e, pa, pb, hasA, hasB)
		m.Edges = append(m.Edges, e)
	}
	return m
}

// ParseSnapshot lê o payload de topology_snapshots.
func ParseSnapshot(payload []byte) (Snapshot, error) {
	var snap Snapshot
	if err := json.Unmarshal(payload, &snap); err != nil {
		return Snapshot{}, fmt.Errorf("foto da topologia: %w", err)
	}
	return snap, nil
}

// Device devolve o device pelo nome do NetBox, com o detalhe do painel. ok
// falso: o device não está na foto.
func (s Snapshot) Device(name string) (Device, bool) {
	for _, d := range s.Devices {
		if d.Name == name {
			return d, true
		}
	}
	return Device{}, false
}

// MapOf monta o mapa de site; site vazio escolhe o primeiro POP (o padrão
// do portal e do export).
func MapOf(snap Snapshot, site string) Map {
	if site == "" {
		if sites := BuildMap(snap, "").Sites; len(sites) > 0 {
			site = sites[0]
		}
	}
	return BuildMap(snap, site)
}

// MapFromSnapshot lê o payload de topology_snapshots e monta o mapa de site
// (ver MapOf).
func MapFromSnapshot(payload []byte, site string) (Map, error) {
	snap, err := ParseSnapshot(payload)
	if err != nil {
		return Map{}, err
	}
	return MapOf(snap, site), nil
}
