package normalize

import (
	"cmp"
	"maps"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// topic é o assunto de um campo, que define o especialista do desempate (R9).
type topic int

const (
	identity topic = iota // sem especialista: nome, site, IP de gerência
	topology              // Netdisco: enlaces, interface pai
	vlans                 // Netdisco: modo da porta, VLANs
	state                 // LibreNMS: estado, velocidade, descrição, inventário
)

func specialist(t topic) model.Origin {
	switch t {
	case topology, vlans:
		return model.OriginNetdisco
	case state:
		return model.OriginLibreNMS
	}
	return ""
}

// Motivos do desempate, na ordem da R9.
const (
	reasonDirect     = "leitura direta"
	reasonSpecialist = "especialista"
	reasonRecent     = "mais recente"
	reasonOrder      = "ordem das fontes"
)

// cand é o valor que uma fonte propõe para um campo; key é o valor já
// normalizado para comparação, idx aponta o membro que o propôs.
type cand struct {
	origin model.Origin
	at     time.Time
	key    string
	idx    int
}

// beats informa se a vence b pela R9 e por quê: leitura direta, depois o
// especialista do assunto, depois o mais recente; empate total vai para a
// ordem alfabética da fonte, para o resultado não depender da entrada.
func beats(a, b cand, t topic) (bool, string) {
	if a.origin.Direct() != b.origin.Direct() {
		return a.origin.Direct(), reasonDirect
	}
	if sp := specialist(t); sp != "" && (a.origin == sp) != (b.origin == sp) {
		return a.origin == sp, reasonSpecialist
	}
	if d := a.at.Sub(b.at); d >= recencyResolution || d <= -recencyResolution {
		return a.at.After(b.at), reasonRecent
	}
	if a.origin != b.origin {
		return a.origin < b.origin, reasonOrder
	}
	return a.idx < b.idx, reasonOrder
}

// recencyResolution: observações com menos que isto de diferença são do
// mesmo ciclo (ex.: as duas fontes lidas em paralelo pelo collect) e não
// desempatam por "mais recente", que seria sorteio; vale a ordem das fontes.
const recencyResolution = time.Minute

// nameKey compara nomes de device entre fontes: DeviceKey sem o sufixo
// "@ip" que uma fonte acrescenta quando tem dois devices com o mesmo nome
// (sources.UniqueNames).
func nameKey(n string) string {
	return generatedSuffix.ReplaceAllString(DeviceKey(n), "")
}

// generatedSuffix é só o sufixo que o Palantir gera (@ip com hífens, ou
// @n2): um "@" ou "#" que faz parte do nome real (cpe@cliente, OLT#1) fica.
var generatedSuffix = regexp.MustCompile(`(@[0-9A-F]+(-[0-9A-F]+){3}|@[0-9A-F:]+:[0-9A-F:]*|@N\d+)$`)

type merger struct {
	div []model.Divergence
}

// pick escolhe o valor de um campo entre os candidatos (já sem os vazios) e
// registra divergência quando eles discordam: nada é resolvido em silêncio.
func (m *merger) pick(kind, key, field string, t topic, cs []cand) (cand, bool) {
	if len(cs) == 0 {
		return cand{}, false
	}
	win := cs[0]
	for _, c := range cs[1:] {
		if ok, _ := beats(c, win, t); ok {
			win = c
		}
	}
	var rival *cand
	for i, c := range cs {
		if c.key == win.key {
			continue
		}
		if rival == nil {
			rival = &cs[i]
		} else if ok, _ := beats(c, *rival, t); ok {
			rival = &cs[i]
		}
	}
	if rival != nil {
		_, reason := beats(win, *rival, t)
		d := model.Divergence{
			Kind: kind, Key: key, Field: field, Reason: reason,
			Chosen: model.Candidate{Origin: win.origin, Value: win.key, At: win.at},
		}
		for _, c := range cs {
			d.Candidates = append(d.Candidates, model.Candidate{Origin: c.origin, Value: c.key, At: c.at})
		}
		slices.SortFunc(d.Candidates, func(a, b model.Candidate) int {
			return cmp.Or(cmp.Compare(a.Origin, b.Origin), a.At.Compare(b.At), cmp.Compare(a.Value, b.Value))
		})
		m.div = append(m.div, d)
	}
	return win, true
}

// member é uma entidade vinda de uma observação.
type member[T any] struct {
	origin model.Origin
	at     time.Time
	v      T
}

// field monta os candidatos de um campo; value devolve "" quando a fonte
// não informou.
func field[T any](ms []member[T], value func(T) string) []cand {
	var cs []cand
	for i, mb := range ms {
		if k := value(mb.v); k != "" {
			cs = append(cs, cand{origin: mb.origin, at: mb.at, key: k, idx: i})
		}
	}
	return cs
}

// Merge junta as observações numa visão única, com a origem de cada campo
// e as divergências entre fontes (R9). O resultado é ordenado e não depende
// da ordem das observações. Observações nil são ignoradas.
func Merge(observations ...*model.Observation) *model.View {
	var obs []*model.Observation
	for _, o := range observations {
		if o != nil {
			obs = append(obs, o)
		}
	}
	slices.SortStableFunc(obs, func(a, b *model.Observation) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), a.At.Compare(b.At))
	})

	m := &merger{}
	v := &model.View{}
	for _, o := range obs {
		v.Sources = append(v.Sources, model.SourceInfo{Source: o.Source, At: o.At, Devices: len(o.Devices)})
	}

	groups := groupDevices(obs)
	nameDivs := map[*devGroup][]model.Divergence{}
	for _, g := range groups {
		nameDivs[g] = nameGroup(g)
	}
	dedupeNames(groups)
	for _, g := range groups {
		for _, d := range nameDivs[g] {
			d.Key = g.name
			m.div = append(m.div, d)
		}
		v.Devices = append(v.Devices, m.device(g))
	}
	idx := newIndex(obs, groups)
	idx.learnIfIndexes(obs)
	// Falhas com o nome do device na visão mesclada, não o da fonte.
	v.Failures = nil
	for _, o := range obs {
		for _, f := range o.Failures {
			if g := idx.resolve(o, f.Device); g != nil {
				f.Device = g.name
			}
			v.Failures = append(v.Failures, f)
		}
	}
	v.Interfaces = m.interfaces(obs, idx)
	v.Links = m.links(obs, idx, v.Interfaces)
	v.VLANs = m.vlans(obs, idx)
	v.IPs = m.ips(obs, idx)
	v.Origins = origins(obs, idx)

	slices.SortFunc(v.Devices, func(a, b model.Device) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(v.Failures, func(a, b model.Failure) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Error, b.Error))
	})
	v.Failures = slices.Compact(v.Failures)
	slices.SortFunc(m.div, func(a, b model.Divergence) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Key, b.Key), cmp.Compare(a.Field, b.Field))
	})
	v.Divergences = m.div
	return v
}

// --- devices ----------------------------------------------------------------

type devGroup struct {
	members    []member[model.Device]
	from       []*model.Observation // observação de cada membro
	name       string               // nome final (nameKey do nome escolhido)
	nameOrigin model.Origin
	platform   string
}

// deviceIndex resolve o device de uma observação pelo nome.
type deviceIndex struct {
	byObs   map[*model.Observation]map[string]*devGroup // nome (DeviceKey) na observação -> grupo
	byName  map[string]*devGroup                        // qualquer nome conhecido -> grupo
	byIP    map[netip.Addr]*devGroup                    // IP de gerência -> grupo
	shared  map[string]bool                             // nameKey de mais de um grupo (nome ambíguo)
	ifIndex map[*devGroup]map[int]string                // ifIndex -> nome canônico, por device
	// Outros identificadores de um device, para achar o vizinho que o LLDP
	// anuncia sem o nome conhecido: MAC do chassi, IP de interface, MAC de
	// interface. Identificador de mais de um device fica com nil (não
	// decide nada).
	byChassis map[string]*devGroup
	byIfIP    map[netip.Addr]*devGroup
	byIfMAC   map[string]*devGroup
}

// groupDevices junta o mesmo device visto por fontes diferentes: mesmo IP de
// gerência ou mesmo nome (sem caixa e sem domínio). Interfaces que citam um
// device ausente da lista criam um grupo só com o nome.
func groupDevices(obs []*model.Observation) []*devGroup {
	type node struct {
		o *model.Observation
		d model.Device
	}
	var nodes []node
	for _, o := range obs {
		seen := map[string]bool{}
		for _, d := range o.Devices {
			nodes = append(nodes, node{o, d})
			seen[DeviceKey(d.Name)] = true
		}
		implicit := func(name string) {
			if k := DeviceKey(name); k != "" && !seen[k] {
				seen[k] = true
				nodes = append(nodes, node{o, model.Device{Name: name}})
			}
		}
		for _, i := range o.Interfaces {
			implicit(i.Device)
		}
		for _, ip := range o.IPs {
			implicit(ip.Device)
		}
		for _, vl := range o.VLANs {
			if vl.Device != "" {
				implicit(vl.Device)
			}
		}
	}

	parent := make([]int, len(nodes))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	// Cada raiz guarda o IP de gerência e as observações do grupo, para que
	// nenhuma união (nem por um nó sem IP, transitivamente) junte devices
	// com IPs diferentes ou dois devices da mesma fonte por nome.
	rootIP := map[int]netip.Addr{}
	rootObs := map[int]map[*model.Observation]bool{}
	for i, n := range nodes {
		if n.d.MgmtIP.IsValid() {
			rootIP[i] = n.d.MgmtIP
		}
		rootObs[i] = map[*model.Observation]bool{n.o: true}
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		keep, gone := min(ra, rb), max(ra, rb)
		parent[gone] = keep
		if !rootIP[keep].IsValid() {
			rootIP[keep] = rootIP[gone]
		}
		for o := range rootObs[gone] {
			rootObs[keep][o] = true
		}
	}
	canJoinByName := func(a, b int) bool {
		ra, rb := find(a), find(b)
		if ra == rb {
			return false
		}
		// O IP de gerência é a identidade do device: IPs diferentes são
		// devices diferentes, mesmo com o mesmo nome.
		ia, ib := rootIP[ra], rootIP[rb]
		if ia.IsValid() && ib.IsValid() && ia != ib {
			return false
		}
		for o := range rootObs[ra] {
			if rootObs[rb][o] {
				return false
			}
		}
		return true
	}
	// Identidade do device: o IP de gerência. Mesmo IP, em qualquer fonte, é
	// o mesmo device; IPs diferentes, devices diferentes. O nome só junta
	// nós em que um dos lados não tem IP, entre fontes diferentes; dentro de
	// uma mesma fonte, dois devices com o mesmo nome continuam separados.
	byIP := map[string]int{}
	for i, n := range nodes {
		if n.d.MgmtIP.IsValid() {
			k := n.d.MgmtIP.String()
			if j, ok := byIP[k]; ok {
				union(i, j)
			} else {
				byIP[k] = i
			}
		}
	}
	byName := map[string][]int{}
	for i, n := range nodes {
		k := nameKey(n.d.Name)
		if k == "" {
			continue
		}
		for _, j := range byName[k] {
			if canJoinByName(i, j) {
				union(i, j)
			}
		}
		byName[k] = append(byName[k], i)
	}

	byRoot := map[int]*devGroup{}
	var groups []*devGroup
	for i, n := range nodes {
		r := find(i)
		g, ok := byRoot[r]
		if !ok {
			g = &devGroup{}
			byRoot[r] = g
			groups = append(groups, g)
		}
		origin := cmp.Or(n.d.Origin, n.o.Source)
		g.members = append(g.members, member[model.Device]{origin: origin, at: n.o.At, v: n.d})
		g.from = append(g.from, n.o)
	}
	return groups
}

// nameGroup escolhe o nome do device mesclado (sem o sufixo "@ip" de uma
// fonte) e devolve a divergência de nome, se houver.
func nameGroup(g *devGroup) []model.Divergence {
	tmp := &merger{}
	win, _ := tmp.pick("device", "", "name", identity, field(g.members, func(d model.Device) string { return nameKey(d.Name) }))
	g.name, g.nameOrigin = win.key, win.origin
	return tmp.div
}

// dedupeNames: dois devices diferentes com o mesmo nome final (ex.: dois
// routers com a identidade padrão) ganham o IP de gerência no nome.
func dedupeNames(groups []*devGroup) {
	count := map[string]int{}
	for _, g := range groups {
		count[g.name]++
	}
	for _, g := range groups {
		if count[g.name] < 2 {
			continue
		}
		for _, mb := range g.members {
			if mb.v.MgmtIP.IsValid() {
				g.name = WithIPSuffix(g.name, mb.v.MgmtIP.String())
				break
			}
		}
	}
	// Sem IP para distinguir: numera, na ordem (determinística) dos grupos.
	seen := map[string]int{}
	for _, g := range groups {
		seen[g.name]++
		if n := seen[g.name]; n > 1 {
			g.name = WithSuffix(g.name, "@N"+strconv.Itoa(n))
		}
	}
}

func (m *merger) device(g *devGroup) model.Device {
	ms := g.members
	nameWin := cand{origin: g.nameOrigin}
	out := model.Device{Name: g.name, Origin: nameWin.origin, FieldOrigins: map[string]model.Origin{"name": nameWin.origin}}
	// O valor gravado é o da fonte vencedora; a comparação usa a forma
	// normalizada do campo (caixa, formato da versão), para não registrar
	// como divergência a mesma informação escrita de outro jeito.
	strNorm := func(name string, t topic, get func(model.Device) string, set func(string), norm func(string) string) {
		cs := field(ms, func(d model.Device) string { return norm(strings.TrimSpace(get(d))) })
		if c, ok := m.pick("device", g.name, name, t, cs); ok {
			set(strings.TrimSpace(get(ms[c.idx].v)))
			out.FieldOrigins[name] = c.origin
		}
	}
	str := func(name string, t topic, get func(model.Device) string, set func(string)) {
		strNorm(name, t, get, set, func(s string) string { return s })
	}
	str("site", identity, func(d model.Device) string { return d.Site }, func(s string) { out.Site = s })
	str("role", identity, func(d model.Device) string { return d.Role }, func(s string) { out.Role = s })
	str("platform", identity, func(d model.Device) string { return d.Platform }, func(s string) { out.Platform = s })
	str("mgmt_ip", identity, func(d model.Device) string {
		if d.MgmtIP.IsValid() {
			return d.MgmtIP.String()
		}
		return ""
	}, func(s string) { out.MgmtIP = netip.MustParseAddr(s) })
	str("serial", state, func(d model.Device) string { return d.Serial }, func(s string) { out.Serial = s })
	strNorm("version", state, func(d model.Device) string { return d.Version }, func(s string) { out.Version = s }, versionKey)
	strNorm("model", state, func(d model.Device) string { return d.Model }, func(s string) { out.Model = s }, strings.ToLower)
	strNorm("vendor", state, func(d model.Device) string { return d.Vendor }, func(s string) { out.Vendor = s }, strings.ToLower)
	strNorm("mac", state, func(d model.Device) string { return d.MAC }, func(s string) { out.MAC = s }, macKey)

	// Vínculos com as ferramentas: o mesmo device com dois ids numa fonte
	// (cadastrado duas vezes) é divergência, não escolha silenciosa (R9).
	idStr := func(n int) string {
		if n > 0 {
			return strconv.Itoa(n)
		}
		return ""
	}
	str("netbox_id", identity, func(d model.Device) string { return idStr(d.IDs.NetBox) },
		func(s string) { out.IDs.NetBox, _ = strconv.Atoi(s) })
	str("librenms_id", identity, func(d model.Device) string { return idStr(d.IDs.LibreNMS) },
		func(s string) { out.IDs.LibreNMS, _ = strconv.Atoi(s) })
	str("netdisco_ip", identity, func(d model.Device) string {
		if d.IDs.NetdiscoIP.IsValid() {
			return d.IDs.NetdiscoIP.String()
		}
		return ""
	}, func(s string) { out.IDs.NetdiscoIP = netip.MustParseAddr(s) })
	g.platform = out.Platform
	return out
}

// huaweiRelease é a versão VRP no formato VxxxRxxxCxx[SPCxxx].
var huaweiRelease = regexp.MustCompile(`(?i)V\d{3}R\d{3}(C\d+)?(SPC\d+)?`)

// versionKey normaliza a versão para comparação: no Huawei, o LibreNMS
// escreve "5.170 (V200R019C10SPC500)" e o Netdisco só "V200R019C10SPC500".
func versionKey(v string) string {
	if m := huaweiRelease.FindString(v); m != "" {
		return strings.ToUpper(m)
	}
	return strings.ToLower(v)
}

func newIndex(obs []*model.Observation, groups []*devGroup) *deviceIndex {
	idx := &deviceIndex{byObs: map[*model.Observation]map[string]*devGroup{}, byName: map[string]*devGroup{},
		byIP: map[netip.Addr]*devGroup{}, shared: map[string]bool{}}
	owners := map[string]*devGroup{}
	for _, g := range groups {
		k := nameKey(g.name)
		if prev, ok := owners[k]; ok && prev != g {
			idx.shared[k] = true
		}
		owners[k] = g
	}
	for _, o := range obs {
		idx.byObs[o] = map[string]*devGroup{}
	}
	for _, g := range groups {
		idx.byName[g.name] = g
	}
	for _, g := range groups {
		for i, mb := range g.members {
			k := DeviceKey(mb.v.Name)
			idx.byObs[g.from[i]][k] = g
			if _, ok := idx.byName[k]; !ok {
				idx.byName[k] = g
			}
			if mb.v.MgmtIP.IsValid() {
				idx.byIP[mb.v.MgmtIP] = g
			}
		}
	}
	idx.learnAliases(obs, groups)
	return idx
}

// learnAliases indexa o MAC do chassi e o IP e o MAC das interfaces de cada
// device. O que aparece em mais de um device fica marcado com nil.
func (idx *deviceIndex) learnAliases(obs []*model.Observation, groups []*devGroup) {
	idx.byChassis = map[string]*devGroup{}
	idx.byIfIP = map[netip.Addr]*devGroup{}
	idx.byIfMAC = map[string]*devGroup{}
	for _, g := range groups {
		for _, mb := range g.members {
			if mac := macKey(mb.v.MAC); mac != "" {
				addAlias(idx.byChassis, mac, g)
			}
		}
	}
	for _, o := range obs {
		for _, ip := range o.IPs {
			if g := idx.byObs[o][DeviceKey(ip.Device)]; g != nil && ip.Address.IsValid() {
				addAlias(idx.byIfIP, ip.Address.Addr(), g)
			}
		}
		for _, i := range o.Interfaces {
			if g := idx.byObs[o][DeviceKey(i.Device)]; g != nil && macKey(i.MAC) != "" {
				addAlias(idx.byIfMAC, macKey(i.MAC), g)
			}
		}
	}
}

func addAlias[K comparable](m map[K]*devGroup, k K, g *devGroup) {
	if prev, ok := m[k]; ok && prev != g {
		m[k] = nil
		return
	}
	m[k] = g
}

// byID acha o device por um identificador anunciado: IP (de gerência, depois
// de interface) ou MAC (do chassi, depois de interface). nil: nenhum device
// ou mais de um.
func (idx *deviceIndex) byID(id string) *devGroup {
	id = strings.TrimSpace(id)
	if a, err := netip.ParseAddr(id); err == nil {
		if g := idx.byIP[a]; g != nil {
			return g
		}
		return idx.byIfIP[a]
	}
	if hw, err := net.ParseMAC(id); err == nil {
		if g, ok := idx.byChassis[hw.String()]; ok {
			return g
		}
		return idx.byIfMAC[hw.String()]
	}
	return nil
}

// resolve devolve o grupo do device citado pela observação o; para vizinhos
// fora das observações, nil.
func (idx *deviceIndex) resolve(o *model.Observation, name string) *devGroup {
	k := DeviceKey(name)
	if g, ok := idx.byObs[o][k]; ok {
		return g
	}
	// Fora da própria observação, um nome que serve a mais de um device
	// (identidade padrão repetida) não decide nada; o IP ainda pode.
	if g, ok := idx.byName[k]; ok && (!idx.shared[nameKey(k)] || k != nameKey(k)) {
		return g
	}
	// Vizinho citado pelo IP ou MAC (Netdisco sem nome do vizinho).
	return idx.byID(name)
}

// resolveRemote acha o vizinho de um enlace: pelo nome anunciado e, se não
// der, pelos outros identificadores (IP, MAC do chassi, DNS).
func (idx *deviceIndex) resolveRemote(o *model.Observation, l model.Link) *devGroup {
	if g := idx.resolve(o, l.B.Device); g != nil {
		return g
	}
	for _, id := range l.RemoteIDs {
		if g := idx.resolve(o, id); g != nil {
			return g
		}
	}
	return nil
}

// ref normaliza uma IfRef: nome final do device e nome canônico da interface.
func (idx *deviceIndex) ref(o *model.Observation, r model.IfRef) model.IfRef {
	return idx.refIn(idx.resolve(o, r.Device), r)
}

// refIn normaliza r como interface do device g (nil: device desconhecido).
func (idx *deviceIndex) refIn(g *devGroup, r model.IfRef) model.IfRef {
	if g != nil {
		return model.IfRef{Device: g.name, Interface: idx.ifName(g, r.Interface)}
	}
	return model.IfRef{Device: DeviceKey(r.Device), Interface: strings.TrimSpace(r.Interface)}
}

// learnIfIndexes registra o nome canônico de cada ifIndex conhecido, para
// traduzir as portas que uma fonte identifica só pelo número (Netdisco nas
// OLTs ZTE) em interfaces, enlaces, IPs e interface pai.
func (idx *deviceIndex) learnIfIndexes(obs []*model.Observation) {
	idx.ifIndex = map[*devGroup]map[int]string{}
	for _, o := range obs {
		for _, i := range o.Interfaces {
			name := strings.TrimSpace(i.Name)
			g := idx.resolve(o, i.Device)
			if g == nil || i.IfIndex <= 0 || name == "" || numeric(name) {
				continue
			}
			canon := CanonicalIfName(g.platform, name)
			if idx.ifIndex[g] == nil {
				idx.ifIndex[g] = map[int]string{}
			}
			if prev, ok := idx.ifIndex[g][i.IfIndex]; !ok || canon < prev {
				idx.ifIndex[g][i.IfIndex] = canon
			}
		}
	}
}

// ifName devolve o nome canônico de uma interface do device g; nome
// numérico é traduzido pelo ifIndex quando outra fonte conhece a porta.
func (idx *deviceIndex) ifName(g *devGroup, raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		return ""
	}
	if numeric(name) {
		n, _ := strconv.Atoi(name)
		if canon, ok := idx.ifIndex[g][n]; ok {
			return canon
		}
		return name
	}
	return CanonicalIfName(g.platform, name)
}

// --- interfaces -------------------------------------------------------------

func boolKey(b *bool) string {
	if b == nil {
		return ""
	}
	return strconv.FormatBool(*b)
}

func vlanListKey(vs []uint16) string {
	s := slices.Clone(vs)
	slices.Sort(s)
	s = slices.Compact(s)
	parts := make([]string, len(s))
	for i, v := range s {
		parts[i] = strconv.Itoa(int(v))
	}
	return strings.Join(parts, ",")
}

// noVLANs é a chave de "nenhuma VLAN tagged" informada pela fonte.
const noVLANs = "nenhuma"

func parseVLANList(s string) []uint16 {
	if s == noVLANs || s == "" {
		return nil
	}
	var out []uint16
	for p := range strings.SplitSeq(s, ",") {
		n, _ := strconv.ParseUint(p, 10, 16)
		out = append(out, uint16(n))
	}
	return out
}

func numeric(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

func (m *merger) interfaces(obs []*model.Observation, idx *deviceIndex) []model.Interface {
	type ifKey struct {
		g    *devGroup
		name string
	}
	byKey := map[ifKey][]member[model.Interface]{}
	var order []ifKey
	add := func(k ifKey, mb member[model.Interface]) {
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], mb)
	}

	// Portas identificadas só pelo ifIndex (Netdisco nas OLTs ZTE) são
	// casadas com a porta de mesmo ifIndex de outra fonte (idx.ifName).
	for _, o := range obs {
		for _, i := range o.Interfaces {
			g := idx.resolve(o, i.Device)
			if g == nil {
				continue // interface sem device: não há a quem atribuir
			}
			mb := member[model.Interface]{origin: cmp.Or(i.Origin, o.Source), at: o.At, v: i}
			name := strings.TrimSpace(i.Name)
			if numeric(name) && mb.v.IfIndex == 0 {
				mb.v.IfIndex, _ = strconv.Atoi(name)
			}
			add(ifKey{g, idx.ifName(g, name)}, mb)
		}
	}

	var out []model.Interface
	for _, k := range order {
		ms := byKey[k]
		key := k.g.name + "|" + k.name
		it := model.Interface{Device: k.g.name, Name: k.name, FieldOrigins: map[string]model.Origin{}}
		set := func(name string, t topic, get func(model.Interface) string, apply func(c cand)) {
			if c, ok := m.pick("interface", key, name, t, field(ms, get)); ok {
				apply(c)
				it.FieldOrigins[name] = c.origin
			}
		}
		set("ifindex", identity, func(i model.Interface) string {
			if i.IfIndex > 0 {
				return strconv.Itoa(i.IfIndex)
			}
			return ""
		}, func(c cand) { it.IfIndex, _ = strconv.Atoi(c.key) })
		set("type", state, func(i model.Interface) string { return i.Type }, func(c cand) { it.Type = c.key })
		set("description", state, func(i model.Interface) string { return strings.TrimSpace(i.Description) },
			func(c cand) { it.Description = c.key })
		set("admin_up", state, func(i model.Interface) string { return boolKey(i.AdminUp) },
			func(c cand) { it.AdminUp = new(c.key == "true") })
		set("oper_up", state, func(i model.Interface) string { return boolKey(i.OperUp) },
			func(c cand) { it.OperUp = new(c.key == "true") })
		set("speed_mbps", state, func(i model.Interface) string {
			if i.SpeedMbps > 0 {
				return strconv.FormatInt(i.SpeedMbps, 10)
			}
			return ""
		}, func(c cand) { it.SpeedMbps, _ = strconv.ParseInt(c.key, 10, 64) })
		set("mtu", state, func(i model.Interface) string {
			if i.MTU > 0 {
				return strconv.Itoa(i.MTU)
			}
			return ""
		}, func(c cand) { it.MTU, _ = strconv.Atoi(c.key) })
		set("mac", state, func(i model.Interface) string { return strings.ToLower(i.MAC) }, func(c cand) { it.MAC = c.key })
		set("mode", vlans, func(i model.Interface) string { return string(i.Mode) }, func(c cand) { it.Mode = model.PortMode(c.key) })
		set("native_vlan", vlans, func(i model.Interface) string {
			if i.NativeVLAN != nil {
				return strconv.Itoa(int(*i.NativeVLAN))
			}
			return ""
		}, func(c cand) {
			n, _ := strconv.ParseUint(c.key, 10, 16)
			it.NativeVLAN = new(uint16(n))
		})
		// Porta com modo informado e sem VLAN tagged diz "nenhuma", que é
		// diferente de não informar: entra no desempate (R9).
		set("tagged_vlans", vlans, func(i model.Interface) string {
			if len(i.TaggedVLANs) == 0 && i.Mode != "" {
				return noVLANs
			}
			return vlanListKey(i.TaggedVLANs)
		}, func(c cand) { it.TaggedVLANs = parseVLANList(c.key) })
		set("parent", topology, func(i model.Interface) string { return idx.ifName(k.g, i.Parent) },
			func(c cand) { it.Parent = c.key })
		if len(it.FieldOrigins) == 0 {
			it.FieldOrigins = nil
		}
		it.Origin = bestOrigin(ms, identity)
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b model.Interface) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// bestOrigin é a fonte de maior prioridade entre os membros.
func bestOrigin[T any](ms []member[T], t topic) model.Origin {
	var best *cand
	for i, mb := range ms {
		c := cand{origin: mb.origin, at: mb.at, idx: i}
		if best == nil {
			best = &c
		} else if ok, _ := beats(c, *best, t); ok {
			best = &c
		}
	}
	if best == nil {
		return ""
	}
	return best.origin
}

// --- enlaces ----------------------------------------------------------------

type linkReport struct {
	local, remote model.IfRef
	source        model.LinkSource
	both          bool
	origin        model.Origin
	at            time.Time
	remoteIDs     []string // só quando o vizinho não foi resolvido
}

func refKey(r model.IfRef) string { return r.Device + "|" + r.Interface }

// links junta os enlaces das fontes. Por convenção, A é o lado que reportou
// o enlace. Se fontes diferentes discordam do vizinho de uma porta, fica o
// vizinho da fonte vencedora (Netdisco é o especialista em topologia) e a
// divergência é registrada.
func (m *merger) links(obs []*model.Observation, idx *deviceIndex, ifs []model.Interface) []model.Link {
	var reports []linkReport
	for _, o := range obs {
		for _, l := range o.Links {
			at := l.LastSeen
			if at.IsZero() {
				at = o.At
			}
			rg := idx.resolveRemote(o, l)
			r := linkReport{
				local: idx.ref(o, l.A), remote: idx.refIn(rg, l.B), source: l.Source, both: l.BothSides,
				origin: cmp.Or(firstOrigin(l.Origins), o.Source), at: at,
			}
			if rg == nil {
				r.remoteIDs = l.RemoteIDs
			}
			reports = append(reports, r)
		}
	}
	completeRemotes(reports, ifs)
	byLocal := map[string][]linkReport{}
	for _, r := range reports {
		byLocal[refKey(r.local)] = append(byLocal[refKey(r.local)], r)
	}

	// Um enlace descartado por perder o desempate numa ponta cai também
	// quando a mesma fonte o reporta pela outra ponta.
	unordered := func(a, b model.IfRef) string {
		x, y := refKey(a), refKey(b)
		if y < x {
			x, y = y, x
		}
		return x + "~" + y
	}
	dropped := map[string]bool{} // origem + par sem ordem
	var candidates []linkReport
	for _, local := range slices.Sorted(maps.Keys(byLocal)) {
		rs := byLocal[local]
		remotesBy := map[model.Origin]map[string]bool{}
		for _, r := range rs {
			if remotesBy[r.origin] == nil {
				remotesBy[r.origin] = map[string]bool{}
			}
			remotesBy[r.origin][refKey(r.remote)] = true
		}
		if len(remotesBy) < 2 || sameSets(remotesBy) {
			candidates = append(candidates, rs...)
			continue
		}
		cs := make([]cand, len(rs))
		for i, r := range rs {
			cs[i] = cand{origin: r.origin, at: r.at, key: refKey(r.remote), idx: i}
		}
		win, _ := m.pick("link", local, "neighbor", topology, cs)
		allowed := remotesBy[win.origin]
		for _, r := range rs {
			if allowed[refKey(r.remote)] {
				candidates = append(candidates, r)
			} else {
				dropped[string(r.origin)+"|"+unordered(r.local, r.remote)] = true
			}
		}
	}
	var kept []linkReport
	for _, r := range candidates {
		if !dropped[string(r.origin)+"|"+unordered(r.local, r.remote)] {
			kept = append(kept, r)
		}
	}

	type pairKey struct{ a, b string }
	byPair := map[pairKey][]linkReport{}
	for _, r := range kept {
		a, b := r.local, r.remote
		if refKey(b) < refKey(a) {
			a, b = b, a
		}
		k := pairKey{refKey(a), refKey(b)}
		byPair[k] = append(byPair[k], r)
	}
	var out []model.Link
	for k, rs := range byPair {
		first := rs[0]
		a, b := first.local, first.remote
		if refKey(b) < refKey(a) {
			a, b = b, a
		}
		l := model.Link{A: a, B: b}
		locals := map[string]bool{}
		var cs []cand
		for i, r := range rs {
			locals[refKey(r.local)] = true
			l.BothSides = l.BothSides || r.both
			if r.at.After(l.LastSeen) {
				l.LastSeen = r.at
			}
			if !slices.Contains(l.Origins, r.origin) {
				l.Origins = append(l.Origins, r.origin)
			}
			for _, id := range r.remoteIDs {
				if !slices.Contains(l.RemoteIDs, id) {
					l.RemoteIDs = append(l.RemoteIDs, id)
				}
			}
			if r.source != "" {
				cs = append(cs, cand{origin: r.origin, at: r.at, key: string(r.source), idx: i})
			}
		}
		l.BothSides = l.BothSides || len(locals) > 1
		if c, ok := m.pick("link", k.a+"~"+k.b, "source", topology, cs); ok {
			l.Source = model.LinkSource(c.key)
		}
		slices.Sort(l.Origins)
		slices.Sort(l.RemoteIDs)
		out = append(out, l)
	}
	slices.SortFunc(out, func(x, y model.Link) int {
		return cmp.Or(cmp.Compare(refKey(x.A), refKey(y.A)), cmp.Compare(refKey(x.B), refKey(y.B)))
	})
	return m.onePerPort(out, ifs)
}

// onePerPort garante um enlace por porta física. Com mais de um vizinho na
// mesma porta, fica o único enlace confirmado pelos dois lados e os outros
// saem; sem um único confirmado (switch não gerenciado no meio, MNDP
// atravessando a rede), todos ficam, nenhum vira cabo (só os dos dois lados
// viram) e a porta vai para a planilha. Interface lógica (VLAN, VPLS,
// bridge) e sem fio (rádio ponto-multiponto) veem vários vizinhos por
// natureza e ficam fora. Nada em silêncio (R9).
func (m *merger) onePerPort(links []model.Link, ifs []model.Interface) []model.Link {
	types := map[string]string{}
	for _, i := range ifs {
		types[refKey(model.IfRef{Device: i.Device, Interface: i.Name})] = i.Type
	}
	byPort := map[string][]int{}
	for i, l := range links {
		for _, e := range []model.IfRef{l.A, l.B} {
			t := types[refKey(e)]
			if e.Interface == "" || VirtualInterface(t, e.Interface) || WirelessInterface(t, e.Interface) {
				continue
			}
			byPort[refKey(e)] = append(byPort[refKey(e)], i)
		}
	}
	ports := slices.Sorted(maps.Keys(byPort))
	winner := map[string]int{}    // porta -> enlace confirmado que ficou
	droppedBy := map[int]string{} // enlace -> porta que o descartou
	for _, port := range ports {
		idxs := byPort[port]
		if len(idxs) < 2 {
			continue
		}
		win, confirmed := -1, 0
		for _, i := range idxs {
			if links[i].BothSides {
				confirmed++
				win = i
			}
		}
		if confirmed != 1 {
			continue
		}
		winner[port] = win
		for _, i := range idxs {
			if _, done := droppedBy[i]; i != win && !done {
				droppedBy[i] = port
			}
		}
	}
	for _, port := range ports {
		other := func(i int) string {
			if refKey(links[i].A) == port {
				return refKey(links[i].B)
			}
			return refKey(links[i].A)
		}
		// Só os enlaces que ficaram ou que esta porta descartou.
		var idxs []int
		for _, i := range byPort[port] {
			if by, gone := droppedBy[i]; !gone || by == port {
				idxs = append(idxs, i)
			}
		}
		if len(idxs) < 2 {
			continue
		}
		d := model.Divergence{Kind: "link", Key: port, Field: "neighbors"}
		var names []string
		for _, i := range idxs {
			l := links[i]
			d.Candidates = append(d.Candidates, model.Candidate{Origin: sliceFirst(l.Origins), Value: other(i), At: l.LastSeen})
			names = append(names, other(i))
		}
		if win, ok := winner[port]; ok {
			d.Chosen = model.Candidate{Origin: sliceFirst(links[win].Origins), Value: other(win), At: links[win].LastSeen}
			d.Reason = "visto pelos dois lados; os outros vizinhos da porta foram descartados"
		} else {
			d.Reason = "porta com mais de um vizinho (" + strings.Join(names, ", ") + ") sem um único confirmado pelos dois lados: nenhum vira cabo"
		}
		m.div = append(m.div, d)
	}
	if len(droppedBy) == 0 {
		return links
	}
	kept := links[:0:0]
	for i, l := range links {
		if _, gone := droppedBy[i]; !gone {
			kept = append(kept, l)
		}
	}
	return kept
}

func sliceFirst[T any](s []T) T {
	var zero T
	if len(s) == 0 {
		return zero
	}
	return s[0]
}

// completeRemotes preenche a porta remota que a fonte não informou (vazia)
// ou informou com um nome que o vizinho não tem (descrição ou MAC da porta
// no LLDP), para que os relatos dos dois lados do mesmo cabo se encontrem:
//   - pelo que outra fonte diz da mesma porta local, quando aponta uma
//     única porta do mesmo vizinho;
//   - pelo relato do outro lado, quando uma única porta do vizinho aponta
//     para esta porta local.
//
// Sem uma resposta única, a porta fica como veio.
func completeRemotes(reports []linkReport, ifs []model.Interface) {
	ports := map[string]map[string]bool{} // device -> interfaces conhecidas
	for _, i := range ifs {
		if ports[i.Device] == nil {
			ports[i.Device] = map[string]bool{}
		}
		ports[i.Device][i.Name] = true
	}
	unknown := func(r model.IfRef) bool {
		return r.Interface == "" || (len(ports[r.Device]) > 0 && !ports[r.Device][r.Interface])
	}
	only := func(set map[string]bool) (string, bool) {
		if len(set) != 1 {
			return "", false
		}
		for k := range set {
			return k, true
		}
		return "", false
	}
	// Mesma porta local, mesmo vizinho, portas remotas conhecidas.
	same := map[string]map[string]bool{}
	// Relatos do outro lado: porta local apontada -> portas do vizinho.
	back := map[string]map[string]bool{}
	for _, r := range reports {
		if !unknown(r.remote) {
			k := refKey(r.local) + "~" + r.remote.Device
			if same[k] == nil {
				same[k] = map[string]bool{}
			}
			same[k][r.remote.Interface] = true
		}
		if r.local.Interface != "" && r.remote.Interface != "" {
			k := refKey(r.remote) + "~" + r.local.Device
			if back[k] == nil {
				back[k] = map[string]bool{}
			}
			back[k][r.local.Interface] = true
		}
	}
	for i := range reports {
		r := &reports[i]
		if !unknown(r.remote) || r.local.Interface == "" {
			continue
		}
		if p, ok := only(same[refKey(r.local)+"~"+r.remote.Device]); ok {
			r.remote.Interface = p
		} else if p, ok := only(back[refKey(r.local)+"~"+r.remote.Device]); ok {
			r.remote.Interface = p
		}
	}
}

func firstOrigin(os []model.Origin) model.Origin {
	if len(os) == 1 {
		return os[0]
	}
	return ""
}

func sameSets(by map[model.Origin]map[string]bool) bool {
	var ref map[string]bool
	for _, s := range by {
		if ref == nil {
			ref = s
			continue
		}
		if len(s) != len(ref) {
			return false
		}
		for k := range s {
			if !ref[k] {
				return false
			}
		}
	}
	return true
}

// --- VLANs, IPs e origens ---------------------------------------------------

func (m *merger) vlans(obs []*model.Observation, idx *deviceIndex) []model.VLAN {
	type vk struct {
		dev string
		id  uint16
	}
	by := map[vk][]member[model.VLAN]{}
	for _, o := range obs {
		for _, vl := range o.VLANs {
			dev := ""
			if vl.Device != "" {
				if g := idx.resolve(o, vl.Device); g != nil {
					dev = g.name
				} else {
					dev = DeviceKey(vl.Device)
				}
			}
			k := vk{dev, vl.ID}
			by[k] = append(by[k], member[model.VLAN]{origin: cmp.Or(vl.Origin, o.Source), at: o.At, v: vl})
		}
	}
	var out []model.VLAN
	for k, ms := range by {
		vl := model.VLAN{Device: k.dev, ID: k.id}
		key := k.dev + "|" + strconv.Itoa(int(k.id))
		// Nome padrão do fabricante ("VLAN 0011") não informa nada: só é
		// usado se nenhuma fonte tiver outro, e não gera divergência.
		named := field(ms, func(v model.VLAN) string {
			if n := strings.TrimSpace(v.Name); !defaultVLANName(n, k.id) {
				return n
			}
			return ""
		})
		if c, ok := m.pick("vlan", key, "name", vlans, named); ok {
			vl.Name, vl.Origin = c.key, c.origin
		} else {
			vl.Origin = bestOrigin(ms, vlans)
			for _, mb := range ms {
				if mb.origin == vl.Origin {
					vl.Name = strings.TrimSpace(mb.v.Name)
					break
				}
			}
		}
		out = append(out, vl)
	}
	slices.SortFunc(out, func(a, b model.VLAN) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.ID, b.ID))
	})
	return out
}

var vlanDefault = regexp.MustCompile(`(?i)^vlan ?0*(\d+)$`)

// defaultVLANName informa se n é o nome padrão da VLAN id ("VLAN 0011").
func defaultVLANName(n string, id uint16) bool {
	if n == "" {
		return true
	}
	m := vlanDefault.FindStringSubmatch(n)
	return m != nil && m[1] == strconv.Itoa(int(id))
}

func (m *merger) ips(obs []*model.Observation, idx *deviceIndex) []model.IPAddr {
	// Chave pelo endereço: o mesmo IP com prefixos diferentes é um IP só,
	// com divergência no prefixo.
	type ik struct {
		g    *devGroup
		addr netip.Addr
	}
	by := map[ik][]member[model.IPAddr]{}
	for _, o := range obs {
		for _, ip := range o.IPs {
			g := idx.resolve(o, ip.Device)
			if g == nil {
				continue // IP sem device
			}
			k := ik{g, ip.Address.Addr()}
			by[k] = append(by[k], member[model.IPAddr]{origin: cmp.Or(ip.Origin, o.Source), at: o.At, v: ip})
		}
	}
	var out []model.IPAddr
	for k, ms := range by {
		key := k.g.name + "|" + k.addr.String()
		bits := ms[0].v.Address.Bits()
		if c, ok := m.pick("ip", key, "prefix", identity, field(ms, func(v model.IPAddr) string {
			return strconv.Itoa(v.Address.Bits())
		})); ok {
			bits, _ = strconv.Atoi(c.key)
		}
		ip := model.IPAddr{Device: k.g.name, Address: netip.PrefixFrom(k.addr, bits)}
		if c, ok := m.pick("ip", key, "interface", identity, field(ms, func(v model.IPAddr) string {
			return idx.ifName(k.g, v.Interface)
		})); ok {
			ip.Interface, ip.Origin = c.key, c.origin
		} else {
			ip.Origin = bestOrigin(ms, identity)
		}
		out = append(out, ip)
	}
	slices.SortFunc(out, func(a, b model.IPAddr) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Address.String(), b.Address.String()))
	})
	return out
}

func origins(obs []*model.Observation, idx *deviceIndex) []model.VLANOrigin {
	var out []model.VLANOrigin
	for _, o := range obs {
		for _, vo := range o.Origins {
			r := idx.ref(o, model.IfRef{Device: vo.Device, Interface: vo.Interface})
			vo.Device, vo.Interface = r.Device, r.Interface
			out = append(out, vo)
		}
	}
	slices.SortFunc(out, func(a, b model.VLANOrigin) int {
		return cmp.Or(cmp.Compare(a.VLAN, b.VLAN), cmp.Compare(a.Device, b.Device),
			cmp.Compare(a.Interface, b.Interface), cmp.Compare(a.Kind, b.Kind))
	})
	return slices.Compact(out)
}

// macKey compara MACs em qualquer formato (02-00-..., 0200.00..., maiúsculas).
func macKey(s string) string {
	if hw, err := net.ParseMAC(strings.TrimSpace(s)); err == nil {
		return hw.String()
	}
	return strings.ToLower(s)
}
