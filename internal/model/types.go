package model

import (
	"net/netip"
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
	// Campos do NetBox (estado pretendido).
	Status            string      `json:"status,omitempty"`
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
}

// VLAN é uma VLAN conhecida num device.
type VLAN struct {
	Device string `json:"device,omitempty"`
	ID     uint16 `json:"id"`
	Name   string `json:"name,omitempty"`
	Origin Origin `json:"origin,omitempty"`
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
}

// Intended é o estado pretendido, lido do NetBox.
type Intended struct {
	At         time.Time   `json:"at"`
	Devices    []Device    `json:"devices"`
	Interfaces []Interface `json:"interfaces"`
	Links      []Link      `json:"links"` // cabos
	VLANs      []VLAN      `json:"vlans"`
	IPs        []IPAddr    `json:"ips"`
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
