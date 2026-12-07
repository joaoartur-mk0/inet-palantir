package model

import (
	"errors"
	"slices"
)

// Tipos de objeto do NetBox que o Palantir cria ou atualiza (ADR 0006).
const (
	KindManufacturer = "manufacturer"
	KindDeviceType   = "device_type"
	KindPlatform     = "platform"
	KindTag          = "tag"
	KindDevice       = "device"
	KindInterface    = "interface"
	KindVLAN         = "vlan"
	KindIP           = "ip"
	KindCable        = "cable"
	KindWirelessLink = "wireless_link"
	KindCableBundle  = "cable_bundle"
)

// Op é a operação de uma mudança. Não existe exclusão: o Palantir nunca
// apaga objeto do NetBox (R4).
type Op string

// Operações aceitas.
const (
	OpCreate Op = "create"
	OpUpdate Op = "update"
)

// Campos das mudanças. Campos de referência (site, role, device_type,
// platform, manufacturer, device, interface, lag, parent, untagged_vlan,
// tagged_vlans, primary_ip, a, b) levam a chave natural do objeto
// referenciado, resolvida para o id do NetBox na gravação.
const (
	FieldName         = "name"
	FieldSlug         = "slug"
	FieldTags         = "tags"
	FieldSite         = "site"
	FieldLocation     = "location"
	FieldRegion       = "region"
	FieldTenant       = "tenant"
	FieldRole         = "role"
	FieldSerial       = "serial"
	FieldFirmware     = "firmware"
	FieldLastSeen     = "last_seen"
	FieldLibreNMSID   = "librenms_id"
	FieldNetdiscoIP   = "netdisco_ip"
	FieldDeviceType   = "device_type"
	FieldManufacturer = "manufacturer"
	FieldModel        = "model"
	FieldPlatform     = "platform"
	FieldPrimaryIP    = "primary_ip"
	FieldStatus       = "status"
	FieldDevice       = "device"
	FieldType         = "type"
	FieldEnabled      = "enabled"
	FieldDescription  = "description"
	FieldMTU          = "mtu"
	FieldSpeed        = "speed" // Mbps; o NetBox guarda em kbps
	FieldMode         = "mode"
	FieldUntaggedVLAN = "untagged_vlan"
	FieldTaggedVLANs  = "tagged_vlans" // VIDs separados por vírgula, em ordem
	FieldLAG          = "lag"
	FieldParent       = "parent"
	FieldInactive     = "porta_inativa" // "true" ou "false": tag porta-inativa
	FieldVID          = "vid"
	FieldAddress      = "address"
	FieldInterface    = "interface"
	FieldA            = "a"
	FieldB            = "b"
	FieldLinkSource   = "link_source"
	FieldBundle       = "bundle" // nome do cable bundle do cabo
	// FieldCredentialProfile é o custom field credential_profile do device:
	// só o nome do perfil, nunca a credencial (R10).
	FieldCredentialProfile = "credential_profile" // #nosec G101 -- nome do campo, não credencial
	// CustomFieldFirmware é o custom field de device onde vai FieldFirmware
	// (decisão de 2026-11-11).
	CustomFieldFirmware = "firmware_version"
)

// Tags que o Palantir usa.
const (
	// TagInactivePort marca porta com estado operacional desativado. É a
	// única tag que o Palantir põe e tira de um objeto existente (ADR 0006).
	TagInactivePort = "porta-inativa"
	// TagMonitor marca o device a provisionar no LibreNMS e no Netdisco (R7).
	TagMonitor = "monitorar"
	// TagImported vai em todo objeto criado pela importação.
	TagImported = "importado-v1"
)

// ProtectedFields é a lista fechada da R5 (ADR 0006): num objeto que já
// existe no NetBox, o Palantir nunca muda estes campos. Na criação, eles
// vêm das regras da configuração.
var ProtectedFields = []string{FieldName, FieldTags, FieldSite, FieldLocation, FieldRegion, FieldTenant, FieldRole}

// IsProtected informa se o campo é protegido num objeto existente (R5).
func IsProtected(field string) bool { return slices.Contains(ProtectedFields, field) }

// Change é uma mudança num campo de um objeto do NetBox.
type Change struct {
	Kind string `json:"kind"`
	Op   Op     `json:"op"`
	// Key é a chave natural do objeto: nome do device, "DEVICE|interface",
	// VID, endereço do IP, "A|if~B|if" do cabo ou slug do cadastro base.
	Key string `json:"key"`
	// ObjectID é o id no NetBox; 0 quando o objeto é criado nesta mesma
	// gravação (resolvido pela Key).
	ObjectID int    `json:"object_id,omitempty"`
	Field    string `json:"field"`
	From     string `json:"from,omitempty"`
	To       string `json:"to"`
	Origin   Origin `json:"origin,omitempty"` // fonte do valor novo
	Reason   string `json:"reason,omitempty"` // regra que escolheu o valor
}

// Plan é o conjunto de mudanças de uma importação ou reconciliação.
type Plan struct {
	Changes []Change `json:"changes"`
	// Refs são os ids no NetBox dos objetos existentes que as mudanças
	// referenciam, por RefKey(kind, key).
	Refs map[string]int `json:"refs,omitempty"`
	// IfTags são as tags atuais de cada interface ("DEVICE|interface"):
	// o NetBox troca a lista inteira, e só porta-inativa pode mudar.
	IfTags map[string][]string `json:"if_tags,omitempty"`
}

// RefKey é a chave de Plan.Refs.
func RefKey(kind, key string) string { return kind + ":" + key }

// InterfaceKey é a chave natural de uma interface.
func InterfaceKey(device, name string) string { return device + "|" + name }

// ApplyResult diz o que uma gravação fez: em dry-run, só Planned (R2).
type ApplyResult struct {
	Mode    Mode     `json:"mode"`
	Planned []Change `json:"planned,omitempty"`
	Applied []Change `json:"applied,omitempty"`
	// Failed são as mudanças que não foram gravadas, com o motivo.
	Failed []FailedChange `json:"failed,omitempty"`
	// Created são os ids dos objetos criados, por RefKey(kind, key).
	Created map[string]int `json:"created,omitempty"`
}

// FailedChange é uma mudança que o NetBox recusou ou que dependia de um
// objeto que não pôde ser criado.
type FailedChange struct {
	Change
	Error string `json:"error"`
}

// ErrUnnamedDevice indica um device sem nome no NetBox (patch panel, PDU,
// módulo): o Palantir identifica devices pelo nome e não o provisiona.
var ErrUnnamedDevice = errors.New("device sem nome no netbox")
