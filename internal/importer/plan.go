package importer

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

// Planilhas (M2.2). Cada linha de Result.Rows vai para uma delas.
const (
	SheetDevices    = "devices"
	SheetInterfaces = "interfaces"
	SheetVLANs      = "vlans"
	SheetIPs        = "ips"
	SheetLinks      = "enlaces"
	SheetUnresolved = "nao_resolvidos"
)

// Ações de uma linha da planilha.
const (
	ActionCreate      = "criar"
	ActionUpdate      = "atualizar"
	ActionKeep        = "igual no netbox"
	ActionUnresolved  = "não resolvido"
	ActionNotObserved = "não observado"
	ActionNotCabled   = "sem cabo"
)

// Tipos de item não resolvido (kind de pending_items).
const (
	UnresolvedNoSite        = "import_sem_site"
	UnresolvedNoRole        = "import_sem_role"
	UnresolvedUnknownSite   = "import_site_inexistente"
	UnresolvedUnknownRole   = "import_role_inexistente"
	UnresolvedMgmtIP        = "import_ip_gerencia_sem_interface"
	UnresolvedIPInterface   = "import_ip_sem_interface"
	UnresolvedCableConflict = "import_cabo_divergente"
	UnresolvedDuplicate     = "import_duplicado"
	UnresolvedIPElsewhere   = "import_ip_em_outro_objeto"
	// Enlace observado com uma ponta que não leva a nenhum device (nem do
	// NetBox, nem das fontes) ou com a porta anunciada inexistente no
	// device: não vira cabo nem entra no mapa, mas também não some em
	// silêncio (R9).
	UnresolvedUnknownNeighbor = "import_vizinho_desconhecido"
	UnresolvedNeighborPort    = "import_porta_do_vizinho_inexistente"
	// Device que só as ferramentas veem, fora do cadastro do Palantir (ADR
	// 0010): não é criado sozinho; vira device legítimo pela aprovação no
	// portal (R0).
	UnresolvedDiscovered = "import_device_descoberto"
)

// MgmtInterface é a interface virtual que recebe o IP de gerência quando
// nenhuma fonte o informa numa interface do device: o NetBox exige o IP
// numa interface para torná-lo primário. O IP de gerência (o do SNMP) é
// sempre o primário. O nome passa por normalize.CanonicalIfName.
const MgmtInterface = "mgmt"

// MgmtDescription vai na interface MgmtInterface criada pelo Palantir e a
// distingue de uma interface real com o mesmo nome.
const MgmtDescription = "IP de gerência (SNMP), sem interface informada pelas fontes"

// Row é uma linha das planilhas de divergências.
type Row struct {
	Sheet    string
	Object   string // chave natural (nome no NetBox quando o objeto existe)
	Field    string
	NetBox   string
	Netdisco string
	LibreNMS string
	Chosen   string
	Reason   string // regra que escolheu o valor
	Action   string
}

// Unresolved é o que o Palantir não conseguiu resolver sozinho (ADR 0006).
// Vai para a planilha nao_resolvidos e para pending_items.
type Unresolved struct {
	Kind   string
	Key    string
	Detail string
	// Attrs são dados do objeto para quem decide (ip, platform, modelo,
	// origem do device descoberto); vão para o detalhe da pendência.
	Attrs map[string]string `json:",omitempty"`
}

// Result é o plano de uma importação.
type Result struct {
	Plan       model.Plan
	Rows       []Row
	Unresolved []Unresolved
	// Devices leva o nome de cada device resolvido na visão ao nome no
	// NetBox (o existente, ou o que será criado).
	Devices map[string]string
	// Presence são as conexões ativas do NetBox que a leitura podia ver
	// (ConnectionKey → vista neste ciclo), para contar a ausência (M4.7).
	// Fora: conexão de device não observado ou que falhou na leitura, e
	// conexão entre devices que não informaram nenhum vizinho.
	Presence map[string]bool
}

// Build compara a visão mesclada com o NetBox e devolve o que criar e
// atualizar para o NetBox refletir o observado (R5, ADR 0006). Nunca gera
// exclusão (R4). É função pura: os mesmos dados dão o mesmo plano (R3).
func Build(view *model.View, nb *model.Intended, rules *config.Import) *Result {
	return BuildWith(view, nb, rules, Options{})
}

// BuildPartial é o Build de uma importação limitada a alguns devices
// (--device): a visão tem só esses devices, mas o NetBox vem inteiro, para
// casar pelo IP e não duplicar IPs nem cabos de devices fora do escopo. O
// que o NetBox tem fora do escopo não entra na planilha de não observados.
func BuildPartial(view *model.View, nb *model.Intended, rules *config.Import) *Result {
	return BuildWith(view, nb, rules, Options{Partial: true})
}

// Override é o site ou a role que um approver escolheu no portal para um
// device novo (M4.3). Vale só na criação: um device que já existe no
// NetBox mantém site e role (R5).
type Override struct {
	Site, Role string
	// By é quem aprovou; vai para a regra da linha (R9).
	By string
}

// Declared é o que um cadastro do portal declara para um device (M4.8),
// usado só na criação: site e role valem antes das regras (e depois da
// aprovação de uma pendência); perfil, descrição e a tag monitorar entram
// no device novo. Num device existente nada muda (R5).
type Declared struct {
	Site, Role, Profile, Description string
	// By é quem cadastrou; vai para a regra da linha (R9).
	By string
	// Unmonitored: criado sem a tag monitorar, por escolha do cadastro
	// (M4.11): não vai ao LibreNMS nem ao Netdisco (R7).
	Unmonitored bool
}

// Options ajusta o Build.
type Options struct {
	// Partial: importação limitada a alguns devices (ver BuildPartial).
	Partial bool
	// Overrides por normalize.DeviceKey do nome na visão.
	Overrides map[string]Override
	// Declared por IP de gerência: os cadastros do portal.
	Declared map[netip.Addr]Declared
	// RequireDeclared: só cria device declarado no cadastro (ADR 0010); o
	// que só as ferramentas veem vira UnresolvedDiscovered.
	RequireDeclared bool
	// Owned: devices do cadastro com os campos do portal valendo (ADR
	// 0010), pelo id no NetBox, com o IP de gerência do cadastro. Neles o
	// observado não troca platform nem modelo, e o IP primário só segue o
	// observado quando é o do cadastro: a diferença fica na planilha.
	Owned map[int]netip.Addr
}

// BuildWith é o Build com opções.
func BuildWith(view *model.View, nb *model.Intended, rules *config.Import, opts Options) *Result {
	// A interface do IP de gerência (MgmtInterface) entra na visão durante
	// o planejamento: cópia rasa, para não alterar a visão de quem chamou.
	v := *view
	v.Interfaces = slices.Clone(view.Interfaces)
	v.IPs = slices.Clone(view.IPs)
	p := newPlanner(&v, nb, rules)
	p.overrides = opts.Overrides
	p.declared = opts.Declared
	p.requireDeclared = opts.RequireDeclared
	p.owned = opts.Owned
	partial := opts.Partial
	p.partial = partial
	p.tags()
	p.devices()
	p.interfaces()
	p.vlans()
	p.ips()
	p.primaryIPs()
	p.cables()
	p.connections()
	if !partial {
		p.notObserved()
	}
	p.finish()
	p.res.Devices = p.devName
	return p.res
}

type planner struct {
	view  *model.View
	nb    *model.Intended
	rules *config.Import
	res   *Result
	// overrides: escolhas do portal para devices novos (M4.3).
	overrides map[string]Override
	declared  map[netip.Addr]Declared
	// requireDeclared: device novo só se declarado (ADR 0010).
	requireDeclared bool
	owned           map[int]netip.Addr
	// partial: importação limitada a alguns devices (BuildPartial).
	partial bool

	div map[string]model.Divergence // "kind|key|field" → divergência da mescla

	nbByIP   map[netip.Addr]*model.Device
	nbByName map[string]*model.Device // DeviceKey
	// devName leva o nome do device na visão ao nome no NetBox (o nome é
	// protegido: o do NetBox vale para device existente).
	devName  map[string]string
	nbToView map[string]string // nome no NetBox → nome na visão
	devNew   map[string]bool   // nome no NetBox → criado nesta importação
	devPlat  map[string]string
	viewDevs map[string]*model.Device // nome na visão

	nbIfs   map[string]*model.Interface // "DEVICE|if" com nomes do NetBox
	ifPlan  map[string]bool             // interfaces que existem ou serão criadas
	viewIfs map[string]bool             // "DEVICE|if" com nomes da visão
	// childVirtual: interfaces virtuais da visão (VLAN, subinterface).
	childVirtual map[string]bool
	ifTyp        map[string]string // tipo final de cada interface (nomes do NetBox)

	usedVLANs map[uint16]bool
	vlanNames map[uint16]string
	created   map[string]bool // RefKey de objetos do cadastro base já planejados
	// newCables são os cabos criados nesta importação (para os bundles).
	newCables []newCable

	mgmtIP map[string]netip.Prefix // nome no NetBox → IP de gerência a usar como primário
	ipOK   map[string]string       // IP que existe ou será criado → device (nome no NetBox) dono
	devIPs map[string][]model.IPAddr
	// typeModels e typeMfr: modelo e fabricante de cada device type, do
	// NetBox e dos planejados nesta importação, por slug.
	typeModels map[string]string
	typeMfr    map[string]string
	plannedMfr map[string]string // nome normalizado → slug dos fabricantes planejados
}

func newPlanner(view *model.View, nb *model.Intended, rules *config.Import) *planner {
	p := &planner{
		view: view, nb: nb, rules: rules,
		res:        &Result{Plan: model.Plan{Refs: map[string]int{}, IfTags: map[string][]string{}}},
		div:        map[string]model.Divergence{},
		nbByIP:     map[netip.Addr]*model.Device{},
		nbByName:   map[string]*model.Device{},
		devName:    map[string]string{},
		nbToView:   map[string]string{},
		devNew:     map[string]bool{},
		devPlat:    map[string]string{},
		viewDevs:   map[string]*model.Device{},
		nbIfs:      map[string]*model.Interface{},
		ifPlan:     map[string]bool{},
		usedVLANs:  map[uint16]bool{},
		vlanNames:  map[uint16]string{},
		created:    map[string]bool{},
		mgmtIP:     map[string]netip.Prefix{},
		ipOK:       map[string]string{},
		ifTyp:      map[string]string{},
		devIPs:     map[string][]model.IPAddr{},
		typeModels: map[string]string{},
		typeMfr:    map[string]string{},
		plannedMfr: map[string]string{},
	}
	for _, dt := range nb.Catalog.DeviceTypes {
		p.typeModels[dt.Slug], p.typeMfr[dt.Slug] = dt.Name, dt.Parent
	}
	for _, ip := range view.IPs {
		p.devIPs[ip.Device] = append(p.devIPs[ip.Device], ip)
	}
	for _, d := range view.Divergences {
		p.div[d.Kind+"|"+d.Key+"|"+d.Field] = d
	}
	for i := range nb.Devices {
		d := &nb.Devices[i]
		if d.MgmtIP.IsValid() {
			p.nbByIP[d.MgmtIP] = d
		}
		p.nbByName[normalize.DeviceKey(d.Name)] = d
		p.res.Plan.Refs[model.RefKey(model.KindDevice, d.Name)] = d.IDs.NetBox
	}
	for i := range nb.Interfaces {
		it := &nb.Interfaces[i]
		key := model.InterfaceKey(it.Device, it.Name)
		p.nbIfs[key] = it
		if it.NetBoxID != 0 {
			p.res.Plan.Refs[model.RefKey(model.KindInterface, key)] = it.NetBoxID
		}
	}
	c := nb.Catalog
	for _, set := range []struct {
		kind  string
		items []model.CatalogItem
	}{
		{model.FieldSite, c.Sites}, {model.FieldRole, c.Roles}, {model.KindManufacturer, c.Manufacturers},
		{model.KindDeviceType, c.DeviceTypes}, {model.KindPlatform, c.Platforms}, {model.KindTag, c.Tags},
		{model.KindCableBundle, c.CableBundles},
	} {
		for _, it := range set.items {
			p.res.Plan.Refs[model.RefKey(set.kind, it.Slug)] = it.ID
		}
	}
	return p
}

// change registra uma mudança e a linha da planilha correspondente.
// viewKey é a chave do objeto na visão (para achar a divergência da mescla).
func (p *planner) change(sheet string, c model.Change, viewKind, viewKey, divField string) {
	if c.Op == model.OpUpdate && model.IsProtected(c.Field) {
		return // R5: campo protegido nunca muda num objeto existente
	}
	p.res.Plan.Changes = append(p.res.Plan.Changes, c)
	action := ActionUpdate
	if c.Op == model.OpCreate {
		action = ActionCreate
	}
	p.row(sheet, c.Key, c.Field, c.From, c.To, c.Reason, action, viewKind, viewKey, divField)
}

func (p *planner) row(sheet, object, field, nbValue, chosen, reason, action, viewKind, viewKey, divField string) {
	r := Row{Sheet: sheet, Object: object, Field: field, NetBox: nbValue, Chosen: chosen, Reason: reason, Action: action}
	if d, ok := p.div[viewKind+"|"+viewKey+"|"+divField]; ok && divField != "" {
		for _, cd := range d.Candidates {
			switch cd.Origin {
			case model.OriginNetdisco:
				r.Netdisco = cd.Value
			case model.OriginLibreNMS:
				r.LibreNMS = cd.Value
			}
		}
		r.Reason = joinReasons(d.Reason, r.Reason)
		delete(p.div, viewKind+"|"+viewKey+"|"+divField)
	}
	p.res.Rows = append(p.res.Rows, r)
}

// joinReasons junta o motivo da mescla e a regra da importação, sem
// separador sobrando quando um deles é vazio.
func joinReasons(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "; ")
}

func (p *planner) unresolved(kind, key, detail string) {
	p.res.Unresolved = append(p.res.Unresolved, Unresolved{Kind: kind, Key: key, Detail: detail})
	p.res.Rows = append(p.res.Rows, Row{Sheet: SheetUnresolved, Object: key, Field: kind, Chosen: detail, Action: ActionUnresolved})
}

// --- cadastro base ---------------------------------------------------------

func (p *planner) has(kind, slug string) bool {
	k := model.RefKey(kind, slug)
	_, ok := p.res.Plan.Refs[k]
	return ok || p.created[k]
}

func (p *planner) createBase(kind, slug string, fields map[string]string) {
	if p.has(kind, slug) {
		return
	}
	p.created[model.RefKey(kind, slug)] = true
	names := slices.Sorted(maps.Keys(fields))
	for _, f := range names {
		p.res.Plan.Changes = append(p.res.Plan.Changes, model.Change{Kind: kind, Op: model.OpCreate, Key: slug, Field: f, To: fields[f], Reason: "cadastro base criado sob demanda"})
	}
	p.res.Rows = append(p.res.Rows, Row{Sheet: SheetDevices, Object: kind + ":" + slug, Field: model.FieldName, Chosen: fields[model.FieldName], Reason: "cadastro base criado sob demanda", Action: ActionCreate})
}

// tags cria, se faltarem, as tags que a importação grava (as outras do
// cadastro base vêm do palantir netbox-init).
func (p *planner) tags() {
	for _, t := range model.BaseTags() {
		if t.ByImport {
			p.createBase(model.KindTag, t.Slug, map[string]string{model.FieldName: t.Name, "color": t.Color, model.FieldDescription: t.Description})
		}
	}
}

// baseTag cria, se faltar, uma das tags base, com o nome, a cor e a
// descrição do netbox-init.
func (p *planner) baseTag(slug string) {
	for _, t := range model.BaseTags() {
		if t.Slug == slug {
			p.createBase(model.KindTag, t.Slug, map[string]string{model.FieldName: t.Name, "color": t.Color, model.FieldDescription: t.Description})
		}
	}
}

var reSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	return strings.Trim(reSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// modelKey compara modelos ignorando caixa, espaços e pontuação, mas não o
// "+": CCR1009-7G-1C-1S e CCR1009-7G-1C-1S+ são modelos diferentes.
func modelKey(m string) string {
	return slugify(strings.ReplaceAll(m, "+", " plus "))
}

// manufacturer devolve o slug do fabricante do device, criando-o se faltar.
func (p *planner) manufacturer(d *model.Device) string {
	slug, name := "", ""
	if v, ok := model.PlatformVendor(d.Platform); ok {
		slug, name = v.Slug, v.Name
	} else if d.Vendor != "" {
		slug, name = slugify(d.Vendor), d.Vendor
	}
	if slug == "" {
		slug, name = "desconhecido", "Desconhecido"
	}
	// Fabricante já cadastrado, ou planejado nesta importação, com outro
	// slug mas o mesmo nome (sem caixa e sem pontuação).
	for _, m := range p.nb.Catalog.Manufacturers {
		if m.Slug == slug || strings.EqualFold(m.Name, name) || slugify(m.Name) == slug {
			return m.Slug
		}
	}
	if planned, ok := p.plannedMfr[slugify(name)]; ok {
		return planned
	}
	p.plannedMfr[slugify(name)] = slug
	p.createBase(model.KindManufacturer, slug, map[string]string{model.FieldName: name})
	return slug
}

var reOIDModel = regexp.MustCompile(`^(enterprises\.|\.?1\.3\.6\.)|^[\d.]+$`)

// usableModel diz se o modelo informado serve como device type (o LibreNMS
// devolve o sysObjectID quando não conhece o modelo).
func usableModel(m string) bool {
	m = strings.TrimSpace(m)
	return m != "" && !reOIDModel.MatchString(m)
}

// deviceType devolve o slug do device type do device, criando o tipo mínimo
// (fabricante e modelo, ADR 0006 item 7) se faltar.
func (p *planner) deviceType(d *model.Device) (slug string, guessed bool) {
	return p.deviceTypeOf(d, "")
}

// deviceTypeModel devolve o modelo do device type pelo slug (do NetBox
// ou planejado nesta importação).
func (p *planner) deviceTypeModel(slug string) string {
	if m, ok := p.typeModels[slug]; ok {
		return m
	}
	return ""
}

// slugTaken diz se o slug de device type já existe, no NetBox ou no plano,
// com outro modelo ou de outro fabricante.
func (p *planner) slugTaken(slug, mfr, modelName string) bool {
	m, ok := p.typeModels[slug]
	return ok && (modelKey(m) != modelKey(modelName) || p.typeMfr[slug] != mfr)
}

// catalogManufacturer devolve o slug do fabricante cadastrado com o nome.
func (p *planner) catalogManufacturer(name string) string {
	for _, m := range p.nb.Catalog.Manufacturers {
		if strings.EqualFold(m.Name, name) {
			return m.Slug
		}
	}
	return ""
}

// deviceTypeOf é o deviceType com o fabricante já escolhido (mfr vazio:
// pela platform ou pelo vendor observado).
func (p *planner) deviceTypeOf(d *model.Device, mfr string) (slug string, guessed bool) {
	if mfr == "" {
		mfr = p.manufacturer(d)
	}
	modelName := strings.TrimSpace(d.Model)
	if !usableModel(modelName) {
		modelName, guessed = "Genérico", true
	}
	for _, slug := range slices.Sorted(maps.Keys(p.typeModels)) {
		if m := p.typeModels[slug]; p.typeMfr[slug] == mfr && modelKey(m) == modelKey(modelName) {
			return slug, guessed
		}
	}
	slug = mfr + "-" + modelKey(modelName)
	if guessed {
		slug = mfr + "-generico"
	}
	// Slug já usado por outro modelo (S5720 x S5720-28X): o novo tipo ganha
	// um sufixo, em vez de apontar o device para o tipo errado.
	base := slug
	for n := 2; p.slugTaken(slug, mfr, modelName); n++ {
		slug = fmt.Sprintf("%s-%d", base, n)
	}
	if _, ok := p.typeModels[slug]; !ok {
		p.typeModels[slug], p.typeMfr[slug] = modelName, mfr
	}
	p.createBase(model.KindDeviceType, slug, map[string]string{model.FieldName: modelName, model.FieldManufacturer: mfr})
	return slug, guessed
}

func (p *planner) platform(d *model.Device) string {
	if d.Platform == "" {
		return ""
	}
	if !p.has(model.KindPlatform, d.Platform) {
		fields := map[string]string{model.FieldName: d.Platform}
		if _, ok := model.PlatformVendor(d.Platform); ok {
			fields[model.FieldManufacturer] = p.manufacturer(d)
		}
		p.createBase(model.KindPlatform, d.Platform, fields)
	}
	return d.Platform
}

// --- devices -----------------------------------------------------------------

// match acha o device do NetBox: pelo IP de gerência; pelo nome só quando
// um dos lados não tem IP (decisão da 0.2: o IP é a identidade).
func (p *planner) match(d *model.Device) *model.Device {
	if d.MgmtIP.IsValid() {
		if nb, ok := p.nbByIP[d.MgmtIP]; ok {
			return nb
		}
	}
	// Device criado antes com o IP como sufixo (mesmo nome de outro, IP
	// diferente) e ainda sem IP primário.
	if d.MgmtIP.IsValid() {
		if nb, ok := p.nbByName[normalize.DeviceKey(normalize.WithIPSuffix(d.Name, d.MgmtIP.String()))]; ok && !nb.MgmtIP.IsValid() {
			return nb
		}
	}
	nb, ok := p.nbByName[normalize.DeviceKey(d.Name)]
	if !ok {
		return nil
	}
	if d.MgmtIP.IsValid() && nb.MgmtIP.IsValid() {
		return nil // mesmo nome, IPs diferentes: devices diferentes
	}
	return nb
}

func (p *planner) devices() {
	for i := range p.view.Devices {
		d := &p.view.Devices[i]
		p.viewDevs[d.Name] = d
		if nb := p.match(d); nb != nil {
			if other, dup := p.nbToView[nb.Name]; dup {
				p.unresolved(UnresolvedDuplicate, d.Name, fmt.Sprintf("casa com o device %s do NetBox, já usado por %s", nb.Name, other))
				continue
			}
			p.updateDevice(d, nb)
		} else {
			p.createDevice(d)
		}
	}
}

func (p *planner) origin(d *model.Device, field string) model.Origin {
	return d.FieldOrigins[field]
}

func (p *planner) updateDevice(d, nb *model.Device) {
	p.devName[d.Name] = nb.Name
	p.nbToView[nb.Name] = d.Name
	p.devPlat[nb.Name] = cmp.Or(d.Platform, nb.Platform)
	upd := func(field, divField, from, to string) {
		if to == "" || to == from {
			if to != "" {
				p.keep(SheetDevices, nb.Name, field, from, model.KindDevice, d.Name, divField)
			}
			return
		}
		p.change(SheetDevices, model.Change{Kind: model.KindDevice, Op: model.OpUpdate, Key: nb.Name, ObjectID: nb.IDs.NetBox,
			Field: field, From: from, To: to, Origin: p.origin(d, divField), Reason: "observado vence (R5)"}, model.KindDevice, d.Name, divField)
	}
	upd(model.FieldSerial, "serial", nb.Serial, d.Serial)
	upd(model.FieldFirmware, "version", nb.Version, d.Version)
	ownedIP, owned := p.owned[nb.IDs.NetBox]
	platformChanged := d.Platform != "" && d.Platform != nb.Platform
	if owned {
		// Campos do portal (ADR 0010): o cadastro decide; o observado só
		// fica registrado na planilha.
		if platformChanged {
			p.row(SheetDevices, nb.Name, model.FieldPlatform, nb.Platform, nb.Platform, reasonOwned+" (observado: "+d.Platform+")",
				ActionKeep, model.KindDevice, d.Name, "platform")
		}
		if usableModel(d.Model) && modelKey(d.Model) != modelKey(nb.Model) {
			p.row(SheetDevices, nb.Name, model.FieldDeviceType, nb.Model, nb.Model, reasonOwned+" (observado: "+d.Model+")",
				ActionKeep, model.KindDevice, d.Name, "model")
		}
		platformChanged = false
	}
	if platformChanged {
		upd(model.FieldPlatform, "platform", nb.Platform, p.platform(d))
	}
	// O NetBox só aceita platform de um fabricante com device type do mesmo
	// fabricante: se a platform observada é de outro, o tipo muda junto
	// (o genérico do fabricante quando a fonte não informa o modelo).
	// Modelo comparado pela forma do slug: "CCR1036 8G 2S+" e "CCR1036-8G-2S+"
	// são o mesmo device type.
	modelChanged := !owned && usableModel(d.Model) && modelKey(d.Model) != modelKey(nb.Model)
	if modelChanged || platformChanged && p.otherVendor(d, nb) {
		mfr := ""
		if !platformChanged && nb.Vendor != "" {
			// Só o modelo mudou: o fabricante continua o do NetBox (o vendor
			// bruto das fontes varia demais para criar outro).
			mfr = p.catalogManufacturer(nb.Vendor)
		}
		slug, _ := p.deviceTypeOf(d, mfr)
		// O tipo escolhido pode ser o mesmo modelo já cadastrado (platform
		// trocada dentro do fabricante): sem mudança.
		if cur := p.deviceTypeModel(slug); cur == "" || modelKey(cur) != modelKey(nb.Model) || p.otherVendor(d, nb) {
			upd(model.FieldDeviceType, "model", nb.Model, slug)
		}
	}
	if d.IDs.LibreNMS != 0 {
		upd(model.FieldLibreNMSID, "librenms_id", idStr(nb.IDs.LibreNMS), idStr(d.IDs.LibreNMS))
	}
	if d.IDs.NetdiscoIP.IsValid() {
		upd(model.FieldNetdiscoIP, "netdisco_ip", addrStr(nb.IDs.NetdiscoIP), d.IDs.NetdiscoIP.String())
	}
	switch {
	case owned && d.MgmtIP.IsValid() && d.MgmtIP != nb.MgmtIP && d.MgmtIP != ownedIP:
		// O IP de gerência é campo do portal: o observado que não é o do
		// cadastro não vira primário.
		p.row(SheetDevices, nb.Name, model.FieldPrimaryIP, addrStr(nb.MgmtIP), addrStr(nb.MgmtIP),
			reasonOwned+" (observado: "+d.MgmtIP.String()+")", ActionKeep, model.KindDevice, d.Name, "mgmt_ip")
	case d.MgmtIP.IsValid() && d.MgmtIP != nb.MgmtIP:
		p.wantPrimary(d, nb.Name, addrStr(nb.MgmtIP))
	case d.MgmtIP.IsValid():
		p.mgmtOnInterface(d, nb.Name, addrStr(nb.MgmtIP), false)
	}
}

// reasonOwned é o motivo na planilha do campo do portal que o observado
// não muda (ADR 0010).
const reasonOwned = "campo do portal: segue o cadastro do Palantir"

// otherVendor diz se o fabricante do device observado (pela platform) é
// outro que o do device type cadastrado no NetBox.
func (p *planner) otherVendor(d, nb *model.Device) bool {
	if _, known := model.PlatformVendor(d.Platform); !known {
		return false
	}
	if nb.Vendor == "" {
		return true // fabricante do tipo atual desconhecido: o tipo segue a platform
	}
	mfr := p.manufacturer(d)
	for _, m := range p.nb.Catalog.Manufacturers {
		if strings.EqualFold(m.Name, nb.Vendor) {
			return m.Slug != mfr
		}
	}
	v, _ := model.PlatformVendor(d.Platform)
	return !strings.EqualFold(v.Name, nb.Vendor)
}

// idStr: número positivo como texto; zero é "não informado".
func idStr(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func addrStr(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

// keep registra na planilha um campo em que as fontes divergiram mas o
// NetBox já tem o valor escolhido.
func (p *planner) keep(sheet, object, field, value, viewKind, viewKey, divField string) {
	if _, ok := p.div[viewKind+"|"+viewKey+"|"+divField]; ok {
		p.row(sheet, object, field, value, value, "", ActionKeep, viewKind, viewKey, divField)
	}
}

func (p *planner) createDevice(d *model.Device) {
	key := normalize.DeviceKey(d.Name)
	if _, ok := p.declared[d.MgmtIP]; p.requireDeclared && (!ok || !d.MgmtIP.IsValid()) {
		p.discovered(d)
		return
	}
	site, siteRule, okSite := p.rules.SiteFor(key, d.MgmtIP)
	role, roleRule, okRole := p.rules.RoleFor(key, d.Platform, d.Model)
	// O cadastro do portal vale antes das regras; a escolha de um approver
	// numa pendência vale antes dos dois. Só aqui, na criação.
	decl, declared := p.declared[d.MgmtIP]
	if declared && d.MgmtIP.IsValid() {
		if decl.Site != "" {
			site, siteRule, okSite = decl.Site, "cadastro de "+decl.By+" no portal", true
		}
		if decl.Role != "" {
			role, roleRule, okRole = decl.Role, "cadastro de "+decl.By+" no portal", true
		}
	}
	if o, ok := p.overrides[key]; ok {
		if o.Site != "" {
			site, siteRule, okSite = o.Site, "aprovação de "+o.By, true
		}
		if o.Role != "" {
			role, roleRule, okRole = o.Role, "aprovação de "+o.By, true
		}
	}
	ok := true
	switch {
	case !okSite:
		p.unresolved(UnresolvedNoSite, d.Name, "nenhuma regra de import.sites casa com o nome ou o IP "+addrStr(d.MgmtIP))
		ok = false
	case !p.has(model.FieldSite, site):
		p.unresolved(UnresolvedUnknownSite, d.Name, fmt.Sprintf("site %q da regra %s não existe no NetBox (crie o site à mão, pelo slug)", site, siteRule))
		ok = false
	}
	switch {
	case !okRole:
		p.unresolved(UnresolvedNoRole, d.Name, fmt.Sprintf("nenhuma regra de import.roles casa (platform %q, modelo %q)", d.Platform, d.Model))
		ok = false
	case !p.has(model.FieldRole, role):
		p.unresolved(UnresolvedUnknownRole, d.Name, fmt.Sprintf("role %q da regra %s não existe no NetBox (rode palantir netbox-init --apply)", role, roleRule))
		ok = false
	}
	if !ok {
		return
	}
	name := d.Name
	// Mesmo nome de um device do NetBox com outro IP: são devices
	// diferentes (identidade por IP) e o nome ganha o IP como sufixo.
	if _, clash := p.nbByName[key]; clash && d.MgmtIP.IsValid() {
		name = normalize.WithIPSuffix(name, d.MgmtIP.String())
	}
	if other, dup := p.nbToView[name]; dup {
		p.unresolved(UnresolvedDuplicate, d.Name, "nome repetido na visão: "+other)
		return
	}
	p.devName[d.Name] = name
	p.nbToView[name] = d.Name
	p.devNew[name] = true
	p.devPlat[name] = d.Platform
	dt, guessed := p.deviceType(d)
	c := func(field, divField, to, reason string) {
		if to == "" {
			return
		}
		p.change(SheetDevices, model.Change{Kind: model.KindDevice, Op: model.OpCreate, Key: name, Field: field, To: to,
			Origin: p.origin(d, divField), Reason: reason}, model.KindDevice, d.Name, divField)
	}
	c(model.FieldName, "name", name, "nome da visão mesclada")
	c(model.FieldSite, "", site, siteRule)
	c(model.FieldRole, "", role, roleRule)
	reason := "modelo observado"
	if guessed {
		reason = "modelo não informado: tipo genérico do fabricante"
	}
	c(model.FieldDeviceType, "model", dt, reason)
	c(model.FieldPlatform, "platform", p.platform(d), "observado")
	c(model.FieldStatus, "", "active", "device observado")
	c(model.FieldSerial, "serial", d.Serial, "observado")
	c(model.FieldFirmware, "version", d.Version, "observado")
	c(model.FieldLibreNMSID, "librenms_id", idStr(d.IDs.LibreNMS), "vínculo com o LibreNMS (M2.4)")
	if d.IDs.NetdiscoIP.IsValid() {
		c(model.FieldNetdiscoIP, "netdisco_ip", d.IDs.NetdiscoIP.String(), "vínculo com o Netdisco (M2.4)")
	}
	if declared && d.MgmtIP.IsValid() {
		by := "cadastro de " + decl.By + " no portal"
		c(model.FieldCredentialProfile, "", decl.Profile, by)
		c(model.FieldDescription, "", decl.Description, by)
		if decl.Unmonitored {
			c(model.FieldTags, "", model.TagImported, "objeto criado pela importação; sem monitorar pelo "+by)
		} else {
			p.baseTag(model.TagMonitor) // criada pelo netbox-init; garantida se faltar
			c(model.FieldTags, "", model.TagImported+","+model.TagMonitor, "objeto criado pela importação; monitorar pelo "+by)
		}
	} else {
		c(model.FieldTags, "", model.TagImported, "objeto criado pela importação")
	}
	if d.MgmtIP.IsValid() {
		p.wantPrimary(d, name, "")
	}
}

// discovered registra o device que só as ferramentas veem e que não está
// no cadastro: nada é criado (R0, ADR 0010); a pendência leva o que o
// portal precisa para a aprovação o cadastrar.
func (p *planner) discovered(d *model.Device) {
	var seen []string
	for _, o := range d.FieldOrigins {
		seen = append(seen, string(o))
	}
	if d.IDs.LibreNMS != 0 {
		seen = append(seen, string(model.OriginLibreNMS))
	}
	if d.IDs.NetdiscoIP.IsValid() {
		seen = append(seen, string(model.OriginNetdisco))
	}
	if d.Origin != "" {
		seen = append(seen, string(d.Origin))
	}
	slices.Sort(seen)
	seen = slices.Compact(seen)
	detail := fmt.Sprintf("visto por %s com o IP %s e fora do cadastro do Palantir: aprove no portal para cadastrar", cmp.Or(strings.Join(seen, ", "), "uma fonte"), cmp.Or(addrStr(d.MgmtIP), "(sem IP de gerência)"))
	u := Unresolved{Kind: UnresolvedDiscovered, Key: d.Name, Detail: detail,
		Attrs: map[string]string{"ip": addrStr(d.MgmtIP), "platform": d.Platform, "modelo": d.Model, "origem": strings.Join(seen, ",")}}
	p.res.Unresolved = append(p.res.Unresolved, u)
	p.res.Rows = append(p.res.Rows, Row{Sheet: SheetUnresolved, Object: d.Name, Field: u.Kind, Chosen: detail, Action: ActionUnresolved})
}

// wantPrimary agenda o IP de gerência como primário do device. O IP
// precisa estar numa interface do device: se nenhuma fonte o informa numa
// interface, mgmtFallback o põe numa. Só fica como não resolvido quando o
// IP é visto numa interface de outro device.
func (p *planner) wantPrimary(d *model.Device, nbName, from string) {
	if pfx, ok := p.mgmtOnInterface(d, nbName, from, true); ok {
		p.mgmtIP[nbName] = pfx
	}
}

// mgmtOnInterface devolve o IP de gerência do device numa interface: a
// informada pelas fontes ou a de mgmtFallback. create diz se o IP ainda
// não é o primário no NetBox: só então a interface MgmtInterface pode ser
// criada e o IP visto em outro device vira não resolvido. Com create
// false, o IP só entra na visão na interface onde o NetBox já o tem, para
// ela seguir observada nas próximas execuções (R3).
func (p *planner) mgmtOnInterface(d *model.Device, nbName, from string, create bool) (netip.Prefix, bool) {
	for _, ip := range p.devIPs[d.Name] {
		if ip.Address.Addr() == d.MgmtIP && ip.Interface != "" {
			return ip.Address, true
		}
	}
	for _, ip := range p.view.IPs {
		if ip.Address.Addr() == d.MgmtIP && ip.Interface != "" && ip.Device != d.Name {
			if create {
				p.unresolved(UnresolvedMgmtIP, nbName, fmt.Sprintf("IP de gerência %s não aparece em nenhuma interface do device, mas aparece em %s (era %q no NetBox)",
					d.MgmtIP, model.InterfaceKey(ip.Device, ip.Interface), from))
			}
			return netip.Prefix{}, false
		}
	}
	return p.mgmtFallback(d, nbName, create)
}

// mgmtFallback põe na visão o IP de gerência que nenhuma fonte informa
// numa interface: na interface do mesmo device onde o NetBox já o tem (em
// qualquer VRF) ou, se create, na interface virtual MgmtInterface, criada
// se faltar. Daí em diante o IP segue o caminho de qualquer IP observado
// (ips, primaryIPs).
func (p *planner) mgmtFallback(d *model.Device, nbName string, create bool) (netip.Prefix, bool) {
	origin := p.origin(d, "mgmt_ip")
	if origin == "" {
		origin = d.Origin
	}
	mgmtIf := p.mgmtIfName(nbName, d.Platform)
	addr := netip.PrefixFrom(d.MgmtIP, d.MgmtIP.BitLen())
	iface := ""
	for _, ip := range p.nb.IPs {
		if ip.Address.Addr() == d.MgmtIP && ip.Device == nbName && ip.Interface != "" {
			iface, addr = ip.Interface, ip.Address
			break
		}
	}
	if iface == "" {
		if !create {
			return netip.Prefix{}, false
		}
		for _, ip := range p.nb.UnassignedIPs {
			if ip.Address.Addr() == d.MgmtIP && ip.VRF == "" && ip.AssignedTo == "" {
				addr = ip.Address // máscara do NetBox vale (R5)
			}
		}
		iface = mgmtIf
	}
	if iface == mgmtIf && !slices.ContainsFunc(p.view.Interfaces, func(it model.Interface) bool { return it.Device == d.Name && it.Name == iface }) {
		p.view.Interfaces = append(p.view.Interfaces, model.Interface{
			Device: d.Name, Name: iface, Type: "propVirtual", Description: MgmtDescription, Origin: origin,
		})
	}
	ip := model.IPAddr{Device: d.Name, Interface: iface, Address: addr, Origin: origin}
	p.view.IPs = append(p.view.IPs, ip)
	p.devIPs[d.Name] = append(p.devIPs[d.Name], ip)
	return addr, true
}

// mgmtIfName é o nome da interface MgmtInterface do device.
func (p *planner) mgmtIfName(nbName, platform string) string {
	return normalize.CanonicalIfName(cmp.Or(platform, p.devPlat[nbName]), MgmtInterface)
}

func (p *planner) primaryIPs() {
	names := slices.Sorted(maps.Keys(p.mgmtIP))
	for _, name := range names {
		pfx := p.mgmtIP[name]
		if p.ipOK[pfx.String()] != name {
			// O IP não será criado (interface não observada, endereço
			// repetido): sem ele, o primário seria recusado pelo NetBox.
			p.unresolved(UnresolvedMgmtIP, name, fmt.Sprintf("IP de gerência %s não pode ser cadastrado; veja nao_resolvidos de ips", pfx))
			continue
		}
		id := 0
		if !p.devNew[name] {
			id = p.res.Plan.Refs[model.RefKey(model.KindDevice, name)]
		}
		from := ""
		if nb, ok := p.nbByName[normalize.DeviceKey(name)]; ok && !p.devNew[name] {
			from = addrStr(nb.MgmtIP)
		}
		viewName := p.nbToView[name]
		p.change(SheetDevices, model.Change{Kind: model.KindDevice, Op: model.OpUpdate, Key: name, ObjectID: id,
			Field: model.FieldPrimaryIP, From: from, To: pfx.String(), Origin: p.origin(p.viewDevs[viewName], "mgmt_ip"),
			Reason: "IP de gerência observado"}, model.KindDevice, viewName, "mgmt_ip")
	}
}

// --- interfaces --------------------------------------------------------------

// netboxModes são os modos 802.1Q que o NetBox conhece.
var netboxModes = map[model.PortMode]string{
	model.ModeAccess:    "access",
	model.ModeTagged:    "tagged",
	model.ModeTaggedAll: "tagged-all",
}

func vlanList(v []uint16) string {
	s := slices.Clone(v)
	slices.Sort(s)
	s = slices.Compact(s)
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = strconv.Itoa(int(x))
	}
	return strings.Join(out, ",")
}

func vlanStr(v *uint16) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(int(*v))
}

func boolStr(b *bool) string {
	if b == nil {
		return ""
	}
	return strconv.FormatBool(*b)
}

func (p *planner) interfaces() {
	// LAGs: interfaces que são pai de outra porta física. Pai de interface
	// virtual (VLAN, subinterface) é interface pai, não LAG.
	plat := map[string]string{}
	for _, d := range p.view.Devices {
		plat[d.Name] = d.Platform
	}
	byKey := map[string]model.Interface{}
	for _, it := range p.view.Interfaces {
		byKey[model.InterfaceKey(it.Device, it.Name)] = it
	}
	// O pai é LAG pelo próprio tipo ou nome (Eth-Trunk, bond, smartgroup),
	// não por ter filhos: a pilha de interfaces das fontes pode vir
	// invertida (VLAN como "pai" da porta física).
	lags := map[string]bool{}
	for _, it := range p.view.Interfaces {
		if it.Parent == "" {
			continue
		}
		pk := model.InterfaceKey(it.Device, it.Parent)
		if parent, ok := byKey[pk]; ok {
			if typ, _ := ifType(plat[it.Device], parent, false); typ == ifLAG {
				lags[pk] = true
			}
		}
	}
	p.childVirtual = map[string]bool{}
	for _, it := range p.view.Interfaces {
		if typ, _ := ifType(plat[it.Device], it, false); typ == ifVirtual {
			p.childVirtual[model.InterfaceKey(it.Device, it.Name)] = true
		}
	}
	p.viewIfs = map[string]bool{}
	for _, it := range p.view.Interfaces {
		p.viewIfs[model.InterfaceKey(it.Device, it.Name)] = true
	}
	for i := range p.view.Interfaces {
		it := &p.view.Interfaces[i]
		nbDev, ok := p.devName[it.Device]
		if !ok {
			continue // device não resolvido
		}
		key := model.InterfaceKey(nbDev, it.Name)
		p.ifPlan[key] = true
		viewKey := model.InterfaceKey(it.Device, it.Name)
		isLAG := lags[viewKey]
		if nb, ok := p.nbIfs[key]; ok {
			p.updateInterface(it, nb, key, viewKey, lags)
		} else {
			p.createInterface(it, nbDev, key, viewKey, isLAG, lags)
		}
	}
}

func (p *planner) ifOrigin(it *model.Interface, field string) model.Origin {
	return it.FieldOrigins[field]
}

// parentField diz se o pai é LAG (campo lag) ou interface pai de uma
// interface virtual (parent). Porta física com pai que não é LAG fica sem
// relação: provavelmente é a pilha invertida de uma VLAN.
func (p *planner) parentField(it *model.Interface, lags map[string]bool) string {
	switch {
	// Virtual antes de LAG: VLAN sobre um LAG (bond1.100) tem pai, não é
	// membro (o NetBox recusa lag em interface virtual).
	case p.childVirtual[model.InterfaceKey(it.Device, it.Name)]:
		return model.FieldParent
	case lags[model.InterfaceKey(it.Device, it.Parent)]:
		return model.FieldLAG
	}
	return ""
}

func (p *planner) createInterface(it *model.Interface, nbDev, key, viewKey string, isLAG bool, lags map[string]bool) {
	c := func(field, divField, to, reason string) {
		if to == "" {
			return
		}
		p.change(SheetInterfaces, model.Change{Kind: model.KindInterface, Op: model.OpCreate, Key: key, Field: field, To: to,
			Origin: p.ifOrigin(it, divField), Reason: reason}, model.KindInterface, viewKey, divField)
	}
	typ, exact := ifType(p.devPlat[nbDev], *it, isLAG)
	p.ifTyp[key] = typ
	reason := "deduzido do tipo IF-MIB e do nome"
	if !exact {
		reason = "palpite pela velocidade (ADR 0006, item 8)"
		if typ == ifOther {
			reason = "tipo não deduzido (ADR 0006, item 8)"
		}
	}
	c(model.FieldDevice, "", nbDev, "")
	c(model.FieldName, "", it.Name, "nome canônico")
	c(model.FieldType, "type", typ, reason)
	c(model.FieldEnabled, "admin_up", boolStr(it.AdminUp), "estado administrativo observado")
	c(model.FieldDescription, "description", trunc(it.Description, maxDescription), "observado")
	if it.MTU > 0 {
		c(model.FieldMTU, "mtu", strconv.Itoa(it.MTU), "observado")
	}
	if it.SpeedMbps > 0 {
		c(model.FieldSpeed, "speed_mbps", strconv.FormatInt(it.SpeedMbps, 10), "observado")
	}
	if mode, ok := netboxModes[it.Mode]; ok {
		c(model.FieldMode, "mode", mode, "observado")
		if it.NativeVLAN != nil {
			c(model.FieldUntaggedVLAN, "native_vlan", vlanStr(it.NativeVLAN), "observado")
			p.useVLAN(*it.NativeVLAN)
		}
		if it.Mode == model.ModeTagged && len(it.TaggedVLANs) > 0 {
			c(model.FieldTaggedVLANs, "tagged_vlans", vlanList(it.TaggedVLANs), "observado")
			for _, v := range it.TaggedVLANs {
				p.useVLAN(v)
			}
		}
	}
	if it.Parent != "" && p.viewIfs[model.InterfaceKey(it.Device, it.Parent)] {
		if f := p.parentField(it, lags); f != "" {
			c(f, "parent", model.InterfaceKey(nbDev, it.Parent), "observado")
		}
	}
	tags := model.TagImported
	if it.OperUp != nil && !*it.OperUp {
		tags += "," + model.TagInactivePort
	}
	c(model.FieldTags, "oper_up", tags, "objeto criado pela importação; porta-inativa pelo estado operacional")
}

func (p *planner) updateInterface(it, nb *model.Interface, key, viewKey string, lags map[string]bool) {
	upd := func(field, divField, from, to, reason string) {
		if to == from {
			if to != "" {
				p.keep(SheetInterfaces, key, field, from, model.KindInterface, viewKey, divField)
			}
			return
		}
		p.change(SheetInterfaces, model.Change{Kind: model.KindInterface, Op: model.OpUpdate, Key: key, ObjectID: nb.NetBoxID,
			Field: field, From: from, To: to, Origin: p.ifOrigin(it, divField), Reason: reason}, model.KindInterface, viewKey, divField)
	}
	// Tipo: só quando a porta passa a ser LAG (o NetBox recusa membro de LAG
	// que não é do tipo lag); fora isso, o tipo cadastrado fica, que pode ser
	// mais preciso que o deduzido (ótica específica).
	p.ifTyp[key] = nb.Type
	if lags[viewKey] && nb.Type != ifLAG {
		upd(model.FieldType, "type", nb.Type, ifLAG, "a porta agrega outras (LAG)")
		p.ifTyp[key] = ifLAG
	}
	if it.AdminUp != nil {
		upd(model.FieldEnabled, "admin_up", boolStr(nb.AdminUp), boolStr(it.AdminUp), "estado administrativo observado")
	}
	if it.Description != "" {
		upd(model.FieldDescription, "description", nb.Description, trunc(it.Description, maxDescription), "observado vence (R5)")
	}
	if it.MTU > 0 {
		upd(model.FieldMTU, "mtu", idStr(nb.MTU), strconv.Itoa(it.MTU), "observado vence (R5)")
	}
	if it.SpeedMbps > 0 {
		upd(model.FieldSpeed, "speed_mbps", int64Str(nb.SpeedMbps), strconv.FormatInt(it.SpeedMbps, 10), "observado vence (R5)")
	}
	// VLANs: só quando a fonte informa o modo da porta. VLAN que sumiu da
	// porta sai da porta (ADR 0006); o objeto VLAN fica (R4).
	if mode, ok := netboxModes[it.Mode]; ok {
		upd(model.FieldMode, "mode", netboxModes[nb.Mode], mode, "observado vence (R5)")
		upd(model.FieldUntaggedVLAN, "native_vlan", vlanStr(nb.NativeVLAN), vlanStr(it.NativeVLAN), "observado vence (R5)")
		// A VLAN só precisa existir (e ser criada) quando a porta muda.
		if it.NativeVLAN != nil && vlanStr(nb.NativeVLAN) != vlanStr(it.NativeVLAN) {
			p.useVLAN(*it.NativeVLAN)
		}
		if it.Mode == model.ModeTagged {
			upd(model.FieldTaggedVLANs, "tagged_vlans", vlanList(nb.TaggedVLANs), vlanList(it.TaggedVLANs), "observado vence (R5)")
			if vlanList(nb.TaggedVLANs) != vlanList(it.TaggedVLANs) {
				for _, v := range it.TaggedVLANs {
					p.useVLAN(v)
				}
			}
		} else if len(nb.TaggedVLANs) > 0 {
			upd(model.FieldTaggedVLANs, "tagged_vlans", vlanList(nb.TaggedVLANs), "", "porta sem VLAN tagged")
		}
	}
	if field := p.parentField(it, lags); field != "" && it.Parent != "" &&
		(p.viewIfs[model.InterfaceKey(it.Device, it.Parent)] || p.nbIfs[model.InterfaceKey(nb.Device, it.Parent)] != nil) {
		from := ""
		if nb.Parent != "" && (field == model.FieldLAG) == nb.ParentLAG {
			from = model.InterfaceKey(nb.Device, nb.Parent)
		}
		upd(field, "parent", from, model.InterfaceKey(nb.Device, it.Parent), "observado vence (R5)")
		// A relação mudou de tipo (lag ↔ parent): a antiga é limpa, senão o
		// NetBox fica com as duas ou recusa (lag em interface virtual).
		if nb.Parent != "" && (field == model.FieldLAG) != nb.ParentLAG {
			old := model.FieldParent
			if nb.ParentLAG {
				old = model.FieldLAG
			}
			upd(old, "parent", model.InterfaceKey(nb.Device, nb.Parent), "", "relação com o pai mudou de tipo")
		}
	}
	if it.OperUp != nil {
		p.res.Plan.IfTags[key] = slices.Clone(nb.Tags)
		inactive := slices.Contains(nb.Tags, model.TagInactivePort)
		upd(model.FieldInactive, "oper_up", strconv.FormatBool(inactive), strconv.FormatBool(!*it.OperUp),
			"porta-inativa espelha o estado operacional (ADR 0006, item 6)")
	}
}

// Limites de tamanho do NetBox 4.7.4 (description das interfaces, name das
// VLANs): acima disso o POST é recusado. O corte vale também na comparação,
// para a reimportação não ver diferença (R3).
const (
	maxDescription = 200
	maxVLANName    = 64
)

// trunc corta em n caracteres e tira os espaços das pontas, como o NetBox
// faz ao gravar: o valor planejado é o que volta na próxima leitura (R3).
func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return strings.TrimSpace(string(r))
}

func int64Str(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// --- VLANs -------------------------------------------------------------------

func (p *planner) useVLAN(v uint16) { p.usedVLANs[v] = true }

// vlans garante uma VLAN global por VID usado em alguma porta (ADR 0006,
// item 5). Só a VLAN global (sem site nem grupo) é reaproveitada.
func (p *planner) vlans() {
	for _, v := range p.view.VLANs {
		if v.Name != "" && p.vlanNames[v.ID] == "" {
			p.vlanNames[v.ID] = v.Name
		}
	}
	byVID := map[uint16][]model.VLAN{}
	for _, v := range p.nb.VLANs {
		byVID[v.ID] = append(byVID[v.ID], v)
	}
	vids := slices.Sorted(maps.Keys(p.usedVLANs))
	for _, vid := range vids {
		key := strconv.Itoa(int(vid))
		existing := byVID[vid]
		var pick *model.VLAN
		for i := range existing {
			if !existing[i].Scoped {
				pick = &existing[i]
				break
			}
		}
		if pick != nil {
			p.res.Plan.Refs[model.RefKey(model.KindVLAN, key)] = pick.NetBoxID
			continue
		}
		name := trunc(cmp.Or(p.vlanNames[vid], fmt.Sprintf("VLAN%04d", vid)), maxVLANName)
		reason := "VLAN usada em porta observada; uma por VID (ADR 0006)"
		if len(existing) > 0 {
			// VLAN de site ou grupo não serve a devices de outros sites (o
			// NetBox recusa): a global é criada ao lado.
			reason += fmt.Sprintf("; %d VLAN(s) com este VID só em site ou grupo", len(existing))
		}
		for _, f := range []struct{ field, to string }{{model.FieldVID, key}, {model.FieldName, name}, {model.FieldTags, model.TagImported}} {
			p.change(SheetVLANs, model.Change{Kind: model.KindVLAN, Op: model.OpCreate, Key: key, Field: f.field, To: f.to, Reason: reason},
				model.KindVLAN, key, "")
		}
	}
}

// --- IPs ---------------------------------------------------------------------

func (p *planner) ips() {
	byAddr := map[netip.Addr][]model.IPAddr{}
	for _, list := range [][]model.IPAddr{p.nb.IPs, p.nb.UnassignedIPs} {
		for _, ip := range list {
			byAddr[ip.Address.Addr()] = append(byAddr[ip.Address.Addr()], ip)
		}
	}
	seen := map[netip.Addr]string{}
	for _, ip := range p.view.IPs {
		nbDev, ok := p.devName[ip.Device]
		if !ok || ip.Interface == "" {
			continue
		}
		pfx := ip.Address.String()
		if other, dup := seen[ip.Address.Addr()]; dup {
			p.unresolved(UnresolvedDuplicate, pfx, fmt.Sprintf("endereço observado em %s e em %s", other, model.InterfaceKey(nbDev, ip.Interface)))
			continue
		}
		seen[ip.Address.Addr()] = model.InterfaceKey(nbDev, ip.Interface)
		ifKey := model.InterfaceKey(nbDev, ip.Interface)
		viewKey := ip.Device + "|" + ip.Address.Addr().String() // chave das divergências de IP na mescla
		if _, ok := p.nbIfs[ifKey]; !ok && !p.ifPlan[ifKey] {
			p.unresolved(UnresolvedIPInterface, pfx, fmt.Sprintf("interface %s não observada", ifKey))
			continue
		}
		nb, exists, why := pickIP(byAddr[ip.Address.Addr()], nbDev, ip.Interface)
		if why != "" {
			p.unresolved(UnresolvedIPElsewhere, pfx, why+"; visto em "+ifKey)
			continue
		}
		if exists && nb.Device == nbDev && nb.Interface != ip.Interface && p.isMgmtIP(ip.Device, nb) {
			// O IP de gerência foi posto na interface MgmtInterface e agora
			// uma fonte o informa noutra interface: mover é decisão de pessoa.
			p.ipOK[pfx] = nbDev
			p.res.Plan.Refs[model.RefKey(model.KindIP, pfx)] = nb.NetBoxID
			p.unresolved(UnresolvedIPElsewhere, pfx, fmt.Sprintf("no NetBox o endereço está em %s (interface do IP de gerência); visto em %s: mova à mão se for o caso",
				model.InterfaceKey(nbDev, nb.Interface), ifKey))
			continue
		}
		if exists && nb.Device == "" && nb.AssignedTo != "" {
			// IP de VM ou de FHRP no NetBox: mover para a interface do device
			// tiraria o endereço de lá. Decisão de pessoa.
			p.unresolved(UnresolvedIPElsewhere, pfx, fmt.Sprintf("no NetBox o endereço está em %s; visto em %s", nb.AssignedTo, ifKey))
			continue
		}
		p.ipOK[pfx] = nbDev
		if !exists {
			for _, f := range []struct{ field, to, div string }{
				{model.FieldAddress, pfx, "prefix"}, {model.FieldInterface, ifKey, "interface"}, {model.FieldStatus, "active", ""}, {model.FieldTags, model.TagImported, ""},
			} {
				p.change(SheetIPs, model.Change{Kind: model.KindIP, Op: model.OpCreate, Key: pfx, Field: f.field, To: f.to,
					Origin: ip.Origin, Reason: "IP observado"}, model.KindIP, viewKey, f.div)
			}
			continue
		}
		p.res.Plan.Refs[model.RefKey(model.KindIP, pfx)] = nb.NetBoxID
		upd := func(field, div, from, to string) {
			if from == to {
				return
			}
			p.change(SheetIPs, model.Change{Kind: model.KindIP, Op: model.OpUpdate, Key: pfx, ObjectID: nb.NetBoxID, Field: field,
				From: from, To: to, Origin: ip.Origin, Reason: "observado vence (R5)"}, model.KindIP, viewKey, div)
		}
		upd(model.FieldAddress, "prefix", nb.Address.String(), pfx)
		from := ""
		if nb.Device != "" {
			from = model.InterfaceKey(nb.Device, nb.Interface)
		}
		upd(model.FieldInterface, "interface", from, ifKey)
	}
}

// isMgmtIP diz se o IP do NetBox é o IP de gerência do device (nome na
// visão) na interface MgmtInterface que o Palantir criou para ele.
func (p *planner) isMgmtIP(viewDev string, nb model.IPAddr) bool {
	d := p.viewDevs[viewDev]
	if d == nil || nb.Address.Addr() != d.MgmtIP || nb.Interface != p.mgmtIfName(nb.Device, "") {
		return false
	}
	it := p.nbIfs[model.InterfaceKey(nb.Device, nb.Interface)]
	return it != nil && it.Description == MgmtDescription
}

// pickIP escolhe, entre os IPs do NetBox com o mesmo endereço, o que a
// importação pode reaproveitar: só da tabela global (as fontes não dizem a
// VRF) e sem ambiguidade. O que já está na interface observada vence. why
// explica quando nenhum pode ser usado sem risco de mexer no IP de outro.
func pickIP(cands []model.IPAddr, dev, iface string) (ip model.IPAddr, exists bool, why string) {
	var global []model.IPAddr
	var vrfs []string
	for _, c := range cands {
		if c.Device == dev && c.Interface == iface {
			return c, true, "" // já está onde foi visto, em qualquer VRF
		}
		if c.VRF != "" {
			vrfs = append(vrfs, c.VRF)
			continue
		}
		global = append(global, c)
	}
	switch {
	case len(global) == 1 && global[0].Device != "" && global[0].Device != dev:
		// No NetBox o endereço está em outro device: tirar de lá sem que
		// ele tenha sido observado seria resolver em silêncio (R9).
		return model.IPAddr{}, false, "no NetBox o endereço está em " + model.InterfaceKey(global[0].Device, global[0].Interface)
	case len(global) == 1:
		return global[0], true, ""
	case len(global) > 1:
		return model.IPAddr{}, false, fmt.Sprintf("o NetBox tem %d IPs com este endereço na tabela global", len(global))
	case len(vrfs) > 0:
		return model.IPAddr{}, false, "no NetBox o endereço só existe na VRF " + strings.Join(vrfs, ", ")
	}
	return model.IPAddr{}, false, ""
}

// --- cabos -------------------------------------------------------------------

func linkKey(a, b string) string {
	if b < a {
		a, b = b, a
	}
	return a + "~" + b
}

func (p *planner) cables() {
	cabled := map[string]string{} // interface → chave do cabo existente
	// Cabo de qualquer status ou para qualquer ponta (patch panel,
	// circuito) também ocupa a interface; a chave fica desconhecida.
	for k, it := range p.nbIfs {
		if it.Cabled {
			cabled[k] = "?"
		}
	}
	for _, l := range p.nb.Links {
		a := model.InterfaceKey(l.A.Device, l.A.Interface)
		b := model.InterfaceKey(l.B.Device, l.B.Interface)
		k := linkKey(a, b)
		cabled[a], cabled[b] = k, k
	}
	// Devices que o vizinho pode ser sem estar resolvido aqui: observados
	// (com pendência própria, como sem site) e os do NetBox que nenhuma
	// fonte observa.
	known := map[string]bool{}
	for _, d := range p.view.Devices {
		known[normalize.DeviceKey(d.Name)] = true
	}
	for _, d := range p.nb.Devices {
		known[normalize.DeviceKey(d.Name)] = true
	}
	for _, l := range p.view.Links {
		da, okA := p.devName[l.A.Device]
		db, okB := p.devName[l.B.Device]
		if !okA || !okB {
			p.unknownNeighbor(l, da, okA, db, okB, known)
			continue
		}
		a, b := model.InterfaceKey(da, l.A.Interface), model.InterfaceKey(db, l.B.Interface)
		if !p.ifPlan[a] || !p.ifPlan[b] {
			p.neighborPortMissing(l, a, b)
			continue
		}
		if !l.BothSides {
			continue // enlace visto de um lado só não vira cabo
		}
		k := linkKey(a, b)
		if cabled[a] == k && cabled[b] == k {
			continue // cabo já existe
		}
		if isWireless(p.ifTyp[a]) && isWireless(p.ifTyp[b]) && !p.unreadable(model.UnreadableWireless) {
			if cabled[a] != "" || cabled[b] != "" {
				p.unresolved(UnresolvedCableConflict, k, fmt.Sprintf("o NetBox tem outra conexão numa das pontas (%s / %s); o Palantir não apaga conexão (R4)",
					cmp.Or(cabled[a], "-"), cmp.Or(cabled[b], "-")))
				continue
			}
			for _, f := range []struct{ field, to string }{{model.FieldA, a}, {model.FieldB, b}, {model.FieldTags, model.TagImported}} {
				p.change(SheetLinks, model.Change{Kind: model.KindWirelessLink, Op: model.OpCreate, Key: k, Field: f.field, To: f.to,
					Origin: firstOrigin(l.Origins), Reason: "enlace sem fio visto pelos dois lados"}, model.KindCable, k, "")
			}
			cabled[a], cabled[b] = k, k
			continue
		}
		if !cableable(p.ifTyp[a]) || !cableable(p.ifTyp[b]) {
			p.res.Rows = append(p.res.Rows, Row{Sheet: SheetLinks, Object: k, Field: model.FieldType,
				Chosen: p.ifTyp[a] + " / " + p.ifTyp[b], Reason: "o NetBox não aceita cabo em interface virtual, LAG, bridge ou sem fio; o enlace fica só na topologia",
				Action: ActionNotCabled})
			continue
		}
		if cabled[a] != "" || cabled[b] != "" {
			p.unresolved(UnresolvedCableConflict, k, fmt.Sprintf("o NetBox tem outro cabo numa das pontas (%s / %s; ? = cabo planejado ou para patch panel); o Palantir não apaga cabo (R4)",
				cmp.Or(cabled[a], "-"), cmp.Or(cabled[b], "-")))
			continue
		}
		reason := "enlace visto pelos dois lados"
		for _, f := range []struct{ field, to string }{
			{model.FieldA, a}, {model.FieldB, b}, {model.FieldLinkSource, string(l.Source)}, {model.FieldTags, model.TagImported},
		} {
			if f.to == "" {
				continue
			}
			p.change(SheetLinks, model.Change{Kind: model.KindCable, Op: model.OpCreate, Key: k, Field: f.field, To: f.to,
				Origin: firstOrigin(l.Origins), Reason: reason}, model.KindCable, k, "")
		}
		cabled[a], cabled[b] = k, k
		p.newCables = append(p.newCables, newCable{a: da, b: db, key: k})
	}
}

// unknownNeighbor registra o enlace cuja outra ponta não leva a nenhum
// device. Não há o que dizer quando as duas pontas faltam, quando a que
// falta é um device conhecido (observado com pendência própria, ou do
// NetBox sem fonte que o observe) ou numa importação parcial, em que a
// visão só tem os devices do escopo.
func (p *planner) unknownNeighbor(l model.Link, da string, okA bool, db string, okB bool, known map[string]bool) {
	local, localDev, remote := l.A, da, l.B
	if !okA {
		local, localDev, remote = l.B, db, l.A
	}
	if okA == okB || p.partial || known[normalize.DeviceKey(remote.Device)] {
		return
	}
	key := model.InterfaceKey(localDev, local.Interface) + "~" + model.InterfaceKey(remote.Device, remote.Interface)
	var others []string
	for _, id := range l.RemoteIDs {
		if !strings.EqualFold(id, remote.Device) {
			others = append(others, id)
		}
	}
	ids := ""
	if len(others) > 0 {
		ids = "; também anunciou " + strings.Join(others, ", ")
	}
	p.unresolved(UnresolvedUnknownNeighbor, key, fmt.Sprintf(
		"a porta %s de %s vê o vizinho %s (porta %s) via %s%s, que não corresponde a nenhum device do NetBox nem das fontes: cadastre o device ou confira o nome anunciado; o enlace não entra no mapa nem vira cabo",
		local.Interface, localDev, remote.Device, cmp.Or(remote.Interface, "-"), cmp.Or(string(l.Source), "LLDP/CDP"), ids))
}

// neighborPortMissing registra o enlace entre devices conhecidos cuja porta
// anunciada não existe no device (nome LLDP diferente do da interface): nem
// observada, nem cadastrada no NetBox. Porta não anunciada (vazia) não tem o
// que conferir, e a importação parcial não vê todas as portas.
func (p *planner) neighborPortMissing(l model.Link, a, b string) {
	if p.partial || l.A.Interface == "" || l.B.Interface == "" {
		return
	}
	var missing []string
	for _, k := range []string{a, b} {
		if _, inNB := p.nbIfs[k]; !p.ifPlan[k] && !inNB {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return // cadastrada no NetBox, só não observada: não vira cabo, mas existe
	}
	p.unresolved(UnresolvedNeighborPort, linkKey(a, b), fmt.Sprintf(
		"enlace %s via %s com porta que não existe no device (%s): confira o nome da porta anunciado pelo vizinho; o enlace não vira cabo",
		linkKey(a, b), cmp.Or(string(l.Source), "LLDP/CDP"), strings.Join(missing, ", ")))
}

// cableable diz se o NetBox aceita cabo numa interface do tipo.
func cableable(typ string) bool {
	switch {
	case typ == ifVirtual, typ == ifLAG, typ == ifBridge, strings.HasPrefix(typ, "ieee802.11"), typ == "other-wireless":
		return false
	}
	return true
}

func firstOrigin(os []model.Origin) model.Origin {
	if len(os) == 0 {
		return ""
	}
	return os[0]
}

// --- não observados e fechamento ---------------------------------------------

// notObserved lista o que o NetBox tem e nenhuma fonte viu. Nada é apagado
// (R4); a planilha mostra para alguém decidir no NetBox.
func (p *planner) notObserved() {
	matched := map[string]bool{}
	for _, n := range p.devName {
		matched[n] = true
	}
	for _, d := range p.nb.Devices {
		if !matched[d.Name] {
			p.res.Rows = append(p.res.Rows, Row{Sheet: SheetDevices, Object: d.Name, Field: "", NetBox: addrStr(d.MgmtIP),
				Reason: "nenhuma fonte observou o device; o Palantir não apaga (R4)", Action: ActionNotObserved})
		}
	}
	for _, it := range p.nb.Interfaces {
		key := model.InterfaceKey(it.Device, it.Name)
		if matched[it.Device] && !p.ifPlan[key] {
			p.res.Rows = append(p.res.Rows, Row{Sheet: SheetInterfaces, Object: key, Field: "",
				Reason: "interface do NetBox não observada; o Palantir não apaga (R4)", Action: ActionNotObserved})
		}
	}
}

// finish põe na planilha as divergências da mescla que não viraram mudança
// (ex.: campo que o NetBox não guarda) e ordena tudo: duas execuções com os
// mesmos dados dão as mesmas planilhas.
func (p *planner) finish() {
	keys := slices.Sorted(maps.Keys(p.div))
	sheet := map[string]string{model.KindDevice: SheetDevices, model.KindInterface: SheetInterfaces, model.KindVLAN: SheetVLANs,
		model.KindIP: SheetIPs, "link": SheetLinks}
	for _, k := range keys {
		d := p.div[k]
		r := Row{Sheet: cmp.Or(sheet[d.Kind], SheetDevices), Object: d.Key, Field: d.Field, Chosen: d.Chosen.Value, Reason: d.Reason, Action: "divergência entre fontes"}
		for _, c := range d.Candidates {
			switch c.Origin {
			case model.OriginNetdisco:
				r.Netdisco = c.Value
			case model.OriginLibreNMS:
				r.LibreNMS = c.Value
			}
		}
		p.res.Rows = append(p.res.Rows, r)
	}
	slices.SortStableFunc(p.res.Rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.Sheet, b.Sheet), cmp.Compare(a.Object, b.Object), cmp.Compare(a.Field, b.Field), cmp.Compare(a.Action, b.Action))
	})
	slices.SortFunc(p.res.Unresolved, func(a, b Unresolved) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Key, b.Key))
	})
}

// SameModel diz se dois nomes de modelo são o mesmo device type ("CCR1036
// 8G 2S+" e "CCR1036-8G-2S+" são).
func SameModel(a, b string) bool { return modelKey(a) == modelKey(b) }
