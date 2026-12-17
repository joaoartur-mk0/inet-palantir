package model

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Origin diz de onde veio um dado: netbox, netdisco, librenms ou
// collector:<nome> (coleta direta).
type Origin string

// Origens conhecidas.
const (
	OriginNetBox   Origin = "netbox"
	OriginNetdisco Origin = "netdisco"
	OriginLibreNMS Origin = "librenms"
	// OriginPortal é o device cadastrado pelo portal (M4.8): declarado por
	// uma pessoa, não observado. Só entra no ciclo quando nenhuma fonte
	// enxerga o IP; senão vale o observado (ADR 0006).
	OriginPortal Origin = "portal"
)

// CollectorOrigin devolve a origem de um coletor direto (ex.: collector:routeros).
func CollectorOrigin(name string) Origin { return Origin("collector:" + name) }

// Direct informa se o dado veio de leitura direta do equipamento (R9).
func (o Origin) Direct() bool { return strings.HasPrefix(string(o), "collector:") }

// Platforms suportadas (slug da platform no NetBox).
const (
	PlatformRouterOSv6  = "routeros-v6"
	PlatformRouterOSv7  = "routeros-v7"
	PlatformHuaweiVRP   = "huawei-vrp"
	PlatformZTEZXAN     = "zte-zxan"
	PlatformZTETitan    = "zte-titan"
	PlatformDatacomDmOS = "datacom-dmos"
)

// Vendor é o fabricante de uma platform no NetBox (slug e nome).
type Vendor struct{ Slug, Name string }

// platformVendors é o fabricante de cada platform conhecida: a importação
// cria device types sob ele e o palantir netbox-init cria as platforms
// ligadas a ele. Fixo por platform porque o vendor bruto das fontes varia
// demais ("Zhongxing Telecom Co.,ltd. (abbr. ZTE)"). Só leitura, pelas
// funções abaixo.
var platformVendors = map[string]Vendor{
	PlatformRouterOSv6:  {"mikrotik", "MikroTik"},
	PlatformRouterOSv7:  {"mikrotik", "MikroTik"},
	PlatformHuaweiVRP:   {"huawei", "Huawei"},
	PlatformZTEZXAN:     {"zte", "ZTE"},
	PlatformZTETitan:    {"zte", "ZTE"},
	PlatformDatacomDmOS: {"datacom", "Datacom"},
}

// PlatformVendor devolve o fabricante da platform conhecida.
func PlatformVendor(platform string) (Vendor, bool) {
	v, ok := platformVendors[platform]
	return v, ok
}

// KnownPlatforms são as platforms com fabricante conhecido, em ordem.
func KnownPlatforms() []string {
	out := make([]string, 0, len(platformVendors))
	for p := range platformVendors {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// BaseTag é uma tag do cadastro base do Palantir.
// ByImport marca a tag que a importação cria se faltar, por gravá-la.
type BaseTag struct {
	Slug, Name, Color, Description string
	ByImport                       bool
}

// BaseTags são as tags que o Palantir usa, criadas pelo palantir
// netbox-init; as que a importação grava ela também cria, se faltarem, com
// o mesmo nome, cor e descrição.
func BaseTags() []BaseTag {
	return []BaseTag{
		{TagMonitor, TagMonitor, "4caf50", "Provisionar no LibreNMS e no Netdisco (R7)", false},
		{TagImported, TagImported, "9e9e9e", "Criado pela importação inicial do Palantir", true},
		{TagInactivePort, TagInactivePort, "ff9800", "Porta com estado operacional desativado; gerida pelo Palantir (ADR 0006)", true},
	}
}

// ExternalIDs liga o mesmo device nas três ferramentas.
type ExternalIDs struct {
	NetBox     int        `json:"netbox,omitempty"`
	LibreNMS   int        `json:"librenms,omitempty"`
	NetdiscoIP netip.Addr `json:"netdisco_ip,omitzero"`
}

// Device é um equipamento, observado ou pretendido.
type Device struct {
	Name     string     `json:"name"` // nome padronizado, ex.: RB-CENTRO-01
	Site     string     `json:"site,omitempty"`
	Role     string     `json:"role,omitempty"`     // RB, SW, OLT, PTP
	Platform string     `json:"platform,omitempty"` // routeros-v7, huawei-vrp, zte-titan, datacom-dmos...
	MgmtIP   netip.Addr `json:"mgmt_ip,omitzero"`
	Serial   string     `json:"serial,omitempty"`
	Version  string     `json:"version,omitempty"`
	Model    string     `json:"model,omitempty"`
	Vendor   string     `json:"vendor,omitempty"`
	// MAC do chassi (base MAC), em minúsculas com dois-pontos; só o
	// Netdisco informa. Não é gravado no NetBox: aparece no portal.
	MAC string `json:"mac,omitempty"`
	// Campos do NetBox (estado pretendido).
	Status            string      `json:"status,omitempty"`
	Description       string      `json:"description,omitempty"`
	Tags              []string    `json:"tags,omitempty"`
	CredentialProfile string      `json:"credential_profile,omitempty"`
	Collect           string      `json:"collect,omitempty"` // custom field palantir_collect: off, api, ssh
	IDs               ExternalIDs `json:"ids,omitzero"`
	Origin            Origin      `json:"origin,omitempty"`
	// FieldOrigins guarda a origem de cada campo depois da mescla (R9).
	FieldOrigins map[string]Origin `json:"field_origins,omitempty"`
}

// PortMode é o modo da porta quanto a VLAN.
type PortMode string

// Modos de porta.
const (
	ModeAccess    PortMode = "access"
	ModeTagged    PortMode = "tagged"
	ModeTaggedAll PortMode = "tagged-all"
	ModePON       PortMode = "pon"
	ModeUplink    PortMode = "uplink"
)

// Interface é uma porta física ou lógica de um device.
type Interface struct {
	Device      string   `json:"device"`
	Name        string   `json:"name"` // nome canônico (normalize.CanonicalIfName)
	IfIndex     int      `json:"ifindex,omitempty"`
	Type        string   `json:"type,omitempty"`
	Description string   `json:"description,omitempty"`
	AdminUp     *bool    `json:"admin_up,omitempty"` // nil quando a fonte não informa
	OperUp      *bool    `json:"oper_up,omitempty"`
	SpeedMbps   int64    `json:"speed_mbps,omitempty"`
	MTU         int      `json:"mtu,omitempty"`
	MAC         string   `json:"mac,omitempty"`
	Mode        PortMode `json:"mode,omitempty"`
	NativeVLAN  *uint16  `json:"native_vlan,omitempty"`
	TaggedVLANs []uint16 `json:"tagged_vlans,omitempty"`
	Parent      string   `json:"parent,omitempty"` // bond/Eth-Trunk ou interface pai de VLAN
	Origin      Origin   `json:"origin,omitempty"`
	// FieldOrigins guarda a origem de cada campo depois da mescla (R9).
	FieldOrigins map[string]Origin `json:"field_origins,omitempty"`
	// Só no NetBox: id, tags e se Parent é um LAG (e não a interface pai
	// de uma subinterface).
	NetBoxID  int      `json:"netbox_id,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	ParentLAG bool     `json:"parent_lag,omitempty"`
	// Cabled: a interface tem cabo no NetBox, de qualquer status e para
	// qualquer ponta (interface, porta de patch panel, circuito).
	Cabled bool `json:"cabled,omitempty"`
}

// IfRef aponta uma interface de um device.
type IfRef struct {
	Device    string `json:"device"`
	Interface string `json:"interface"`
}

// LinkSource diz como um enlace foi descoberto ou declarado.
type LinkSource string

// Origens de enlace (custom field link_source do cabo no NetBox).
const (
	LinkLLDP      LinkSource = "lldp"
	LinkCDP       LinkSource = "cdp"
	LinkMNDP      LinkSource = "mndp"
	LinkDescricao LinkSource = "descricao"
	LinkManual    LinkSource = "manual"
)

// Link é uma ligação entre duas interfaces.
type Link struct {
	A         IfRef      `json:"a"`
	B         IfRef      `json:"b"`
	Source    LinkSource `json:"source,omitempty"`
	BothSides bool       `json:"both_sides"`
	LastSeen  time.Time  `json:"last_seen,omitzero"`
	Origins   []Origin   `json:"origins,omitempty"`
	// RemoteIDs são outros identificadores que o vizinho (B) anunciou: IP,
	// MAC do chassi, nome DNS. A mescla os usa para achar o device quando o
	// nome não basta; na visão mesclada, só ficam quando o vizinho não foi
	// resolvido (vão para a pendência de vizinho desconhecido).
	RemoteIDs []string `json:"remote_ids,omitempty"`
	NetBoxID  int      `json:"netbox_id,omitempty"` // id do cabo, só no NetBox
	// Só no NetBox (M4.7): status da conexão (connected ou
	// decommissioning), se é um wireless link em vez de cabo e o bundle
	// do cabo (nome), se houver.
	Status   string `json:"status,omitempty"`
	Wireless bool   `json:"wireless,omitempty"`
	Bundle   string `json:"bundle,omitempty"`
}

// Listas opcionais do NetBox (Intended.Unreadable, M4.7).
const (
	UnreadableWireless = "wireless-links"
	UnreadableBundles  = "cable-bundles"
)

// Status de uma conexão no NetBox (cabo ou wireless link). Retirar uma
// conexão é passá-la para decommissioning, nunca apagá-la (R4).
const (
	LinkConnected       = "connected"
	LinkDecommissioning = "decommissioning"
)

// VLAN é uma VLAN conhecida num device.
type VLAN struct {
	Device string `json:"device,omitempty"`
	ID     uint16 `json:"id"`
	Name   string `json:"name,omitempty"`
	Origin Origin `json:"origin,omitempty"`
	// Só no NetBox: id e se a VLAN pertence a um site ou grupo. A VLAN do
	// Palantir é global, uma por VID (ADR 0006).
	NetBoxID int  `json:"netbox_id,omitempty"`
	Scoped   bool `json:"scoped,omitempty"`
}

// OriginKind é o tipo de origem de uma VLAN.
type OriginKind string

// Tipos de origem de VLAN.
const (
	OriginGateway   OriginKind = "gateway"
	OriginPPPoE     OriginKind = "pppoe"
	OriginDHCP      OriginKind = "dhcp"
	OriginDeclarada OriginKind = "declarada"
)

// VLANOrigin é onde uma VLAN nasce (gateway, PPPoE server, DHCP...).
type VLANOrigin struct {
	VLAN      uint16     `json:"vlan"`
	Device    string     `json:"device"`
	Interface string     `json:"interface"`
	Kind      OriginKind `json:"kind"`
}

// IPAddr é um endereço configurado numa interface.
type IPAddr struct {
	Device    string       `json:"device"`
	Interface string       `json:"interface,omitempty"`
	Address   netip.Prefix `json:"address"`
	Origin    Origin       `json:"origin,omitempty"`
	NetBoxID  int          `json:"netbox_id,omitempty"` // só no NetBox
	// AssignedTo é o tipo do objeto quando o IP do NetBox está atribuído a
	// algo que não é interface de device (VM, grupo FHRP).
	AssignedTo string `json:"assigned_to,omitempty"`
	// VRF do IP no NetBox; vazio é a tabela global.
	VRF string `json:"vrf,omitempty"`
}

// Failure é a falha de leitura de um device; vira finding collect_failed
// sem interromper o ciclo (R11).
type Failure struct {
	Device string `json:"device"`
	Error  string `json:"error"`
}

// Observation é o que uma fonte viu num ciclo.
type Observation struct {
	Source     Origin       `json:"source"`
	At         time.Time    `json:"at"`
	Devices    []Device     `json:"devices"`
	Interfaces []Interface  `json:"interfaces"`
	Links      []Link       `json:"links"`
	VLANs      []VLAN       `json:"vlans"`
	Origins    []VLANOrigin `json:"origins,omitempty"`
	IPs        []IPAddr     `json:"ips"`
	Failures   []Failure    `json:"failures,omitempty"`
	// Listed são todos os devices que a fonte lista, também os que
	// falharam na leitura ou que ela não consulta (desativados no
	// LibreNMS): a presença na ferramenta não depende de o detalhe ter
	// sido lido (R0, ADR 0010).
	Listed []Listed `json:"listed,omitempty"`
}

// Listed é um device da listagem de uma ferramenta.
type Listed struct {
	IP       netip.Addr `json:"ip,omitzero"`
	LibreNMS int        `json:"librenms_id,omitempty"`
}

// Intended é o estado pretendido, lido do NetBox.
type Intended struct {
	At         time.Time   `json:"at"`
	Devices    []Device    `json:"devices"`
	Interfaces []Interface `json:"interfaces"`
	Links      []Link      `json:"links"` // cabos
	VLANs      []VLAN      `json:"vlans"`
	IPs        []IPAddr    `json:"ips"`
	// UnassignedIPs são os IPs do NetBox sem interface de device (livres ou
	// de VM e FHRP, em AssignedTo): a importação reaproveita os livres em vez
	// de criar outro com o mesmo endereço. Só no snapshot completo.
	UnassignedIPs []IPAddr `json:"unassigned_ips,omitempty"`
	// Catalog é o cadastro base, para resolver referências na gravação.
	Catalog Catalog `json:"catalog,omitzero"`
	// Unreadable são as listas opcionais que o token não pode ler (sem
	// permissão ou rota): wireless-links e cable-bundles (M4.7). O ciclo
	// segue sem elas, e o plano não cria esses objetos.
	Unreadable []string `json:"unreadable,omitempty"`
}

// CatalogItem é um objeto do cadastro base do NetBox.
type CatalogItem struct {
	ID   int    `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	// Parent é o slug do fabricante, nos device types e nas platforms.
	Parent string `json:"parent,omitempty"`
}

// Catalog é o cadastro base do NetBox.
type Catalog struct {
	Sites         []CatalogItem `json:"sites,omitempty"`
	Roles         []CatalogItem `json:"roles,omitempty"`
	Manufacturers []CatalogItem `json:"manufacturers,omitempty"`
	DeviceTypes   []CatalogItem `json:"device_types,omitempty"`
	Platforms     []CatalogItem `json:"platforms,omitempty"`
	Tags          []CatalogItem `json:"tags,omitempty"`
	// CableBundles são os bundles de cabos, por nome (Slug = Name).
	CableBundles []CatalogItem `json:"cable_bundles,omitempty"`
}

// Candidate é um valor proposto por uma fonte para um campo.
type Candidate struct {
	Origin Origin    `json:"origin"`
	Value  string    `json:"value"`
	At     time.Time `json:"at"`
}

// Divergence registra fontes que discordam num campo e como o desempate
// foi feito: nenhuma divergência é resolvida em silêncio (R9).
type Divergence struct {
	Kind       string      `json:"kind"` // device, interface, link, vlan, ip
	Key        string      `json:"key"`  // ex.: RB-CENTRO-01 ou RB-CENTRO-01|ether1
	Field      string      `json:"field"`
	Chosen     Candidate   `json:"chosen"`
	Candidates []Candidate `json:"candidates"`
	Reason     string      `json:"reason"` // leitura direta, especialista, mais recente, ordem das fontes
}

// SourceInfo resume uma observação usada na mescla.
type SourceInfo struct {
	Source  Origin    `json:"source"`
	At      time.Time `json:"at"`
	Devices int       `json:"devices"`
}

// View é a visão observada única, mesclada de várias observações, com a
// origem de cada dado e as divergências encontradas.
type View struct {
	Sources     []SourceInfo `json:"sources"`
	Devices     []Device     `json:"devices"`
	Interfaces  []Interface  `json:"interfaces"`
	Links       []Link       `json:"links"`
	VLANs       []VLAN       `json:"vlans"`
	Origins     []VLANOrigin `json:"origins,omitempty"`
	IPs         []IPAddr     `json:"ips"`
	Divergences []Divergence `json:"divergences"`
	Failures    []Failure    `json:"failures,omitempty"`
	// Unavailable são as fontes que não responderam: a visão foi montada
	// sem elas.
	Unavailable []SourceError `json:"unavailable,omitempty"`
}

// SourceError é uma fonte inteira indisponível num ciclo.
type SourceError struct {
	Source Origin `json:"source"`
	Error  string `json:"error"`
}
