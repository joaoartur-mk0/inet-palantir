package librenms

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

// Rotas e campos: docs/apis/librenms/README.md e respostas.md (LibreNMS
// 26.10.2, API v0). Os campos variam entre número e texto conforme a rota;
// os tipos de httpapi aceitam os dois.

// portColumns são as colunas pedidas em get_device_ports (sem columns, a
// rota devolve só ifName).
const portColumns = "port_id,device_id,ifIndex,ifName,ifDescr,ifAlias,ifType,ifAdminStatus,ifOperStatus," +
	"ifSpeed,ifMtu,ifPhysAddress,ifVlan,ifTrunk,ifLastChange,deleted,disabled,ignore,portName"

// Client lê a API v0 do LibreNMS. Só GET nesta versão; as gravações do
// MonitorRegistry (0.4) recebem Mode (R2).
type Client struct {
	api    *httpapi.Client
	health *httpapi.Client // só para o Ping: não espera na fila das leituras
}

// NewClient cria o cliente com o token (Authorization: Bearer).
func NewClient(baseURL string, api config.API, token config.Secret) (*Client, error) {
	auth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token.Reveal()) }
	c, err := httpapi.New("librenms", baseURL, api, auth)
	if err != nil {
		return nil, err
	}
	// O /readyz não pode esperar na fila das leituras em andamento: cliente
	// próprio, uma requisição por vez.
	h, err := httpapi.New("librenms", baseURL, config.API{Concurrency: 1, Timeout: api.Timeout}, auth)
	if err != nil {
		return nil, err
	}
	return &Client{api: c, health: h}, nil
}

// Ping faz uma leitura autenticada leve (GET /api/v0/ping), para o /readyz.
func (c *Client) Ping(ctx context.Context) error {
	var v struct{}
	return c.health.Get(ctx, "/api/v0/ping", nil, &v)
}

// Device é um device de list_devices.
type Device struct {
	ID       httpapi.Int  `json:"device_id"`
	Hostname httpapi.Str  `json:"hostname"`
	SysName  httpapi.Str  `json:"sysName"`
	IP       httpapi.Str  `json:"ip"`
	OS       httpapi.Str  `json:"os"`
	Version  httpapi.Str  `json:"version"`
	Hardware httpapi.Str  `json:"hardware"`
	Serial   httpapi.Str  `json:"serial"`
	SysDescr httpapi.Str  `json:"sysDescr"`
	Disabled httpapi.Bool `json:"disabled"`
}

// Port é uma porta de get_device_ports, com as VLANs (with=vlans).
type Port struct {
	ID          httpapi.Int  `json:"port_id"`
	IfIndex     httpapi.Int  `json:"ifIndex"`
	IfName      httpapi.Str  `json:"ifName"`
	IfDescr     httpapi.Str  `json:"ifDescr"`
	IfAlias     httpapi.Str  `json:"ifAlias"`
	IfType      httpapi.Str  `json:"ifType"`
	AdminStatus httpapi.Str  `json:"ifAdminStatus"`
	OperStatus  httpapi.Str  `json:"ifOperStatus"`
	Speed       httpapi.Int  `json:"ifSpeed"` // bits/s
	MTU         httpapi.Int  `json:"ifMtu"`
	PhysAddress httpapi.Str  `json:"ifPhysAddress"`
	IfVlan      httpapi.Int  `json:"ifVlan"`
	Deleted     httpapi.Bool `json:"deleted"`
	Disabled    httpapi.Bool `json:"disabled"` // coleta da porta desligada: estado parado
	VLANs       []PortVLAN   `json:"vlans"`
}

// PortVLAN é a VLAN de uma porta.
type PortVLAN struct {
	VLAN     httpapi.Int  `json:"vlan"`
	Untagged httpapi.Bool `json:"untagged"`
}

// VLAN é uma VLAN de get_vlans.
type VLAN struct {
	VLAN httpapi.Int `json:"vlan_vlan"`
	Name httpapi.Str `json:"vlan_name"`
}

// Link é um enlace de get_links.
type Link struct {
	LocalPortID    httpapi.Int   `json:"local_port_id"`
	RemoteDeviceID httpapi.Int   `json:"remote_device_id"`
	RemoteHostname httpapi.Str   `json:"remote_hostname"`
	RemotePort     httpapi.Str   `json:"remote_port"`
	Protocol       httpapi.Str   `json:"protocol"`
	Active         *httpapi.Bool `json:"active"` // nil quando a versão não informa
}

// Address é um endereço de get_device_ip_addresses (IPv4 ou IPv6).
type Address struct {
	PortID   httpapi.Int `json:"port_id"`
	IPv4     httpapi.Str `json:"ipv4_address"`
	IPv4Len  httpapi.Int `json:"ipv4_prefixlen"`
	IPv6     httpapi.Str `json:"ipv6_address"`
	IPv6Len  httpapi.Int `json:"ipv6_prefixlen"`
	IPv6Comp httpapi.Str `json:"ipv6_compressed"`
}

// Inventory é um item de get_inventory_for_device.
type Inventory struct {
	Class       httpapi.Str `json:"entPhysicalClass"`
	ContainedIn httpapi.Int `json:"entPhysicalContainedIn"`
	Serial      httpapi.Str `json:"entPhysicalSerialNum"`
}

// StackMapping é uma relação de get_port_stack: high é a porta agregada
// (port-channel, Eth-Trunk), low é o membro.
type StackMapping struct {
	HighPortID httpapi.Int `json:"high_port_id"`
	LowPortID  httpapi.Int `json:"low_port_id"`
}

// Devices lista todos os devices (list_devices, type=all).
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var r struct {
		Devices []Device `json:"devices"`
	}
	// 404 aqui não é "nenhum device": é URL base errada (ou API desligada),
	// e a fonte precisa aparecer como indisponível.
	err := c.api.Get(ctx, "/api/v0/devices", url.Values{"type": {"all"}}, &r)
	return r.Devices, err
}

func devicePath(id int64, what ...string) string {
	return httpapi.Path(append([]string{"api", "v0", "devices", strconv.FormatInt(id, 10)}, what...)...)
}

// Ports lê as portas do device, com VLANs.
func (c *Client) Ports(ctx context.Context, id int64) ([]Port, error) {
	var r struct {
		Ports []Port `json:"ports"`
	}
	q := url.Values{"columns": {portColumns}, "with": {"vlans"}}
	return r.Ports, notFoundIsEmpty(c.api.Get(ctx, devicePath(id, "ports"), q, &r))
}

// VLANs lê as VLANs do device.
func (c *Client) VLANs(ctx context.Context, id int64) ([]VLAN, error) {
	var r struct {
		VLANs []VLAN `json:"vlans"`
	}
	return r.VLANs, notFoundIsEmpty(c.api.Get(ctx, devicePath(id, "vlans"), nil, &r))
}

// Links lê os enlaces LLDP/CDP do device.
func (c *Client) Links(ctx context.Context, id int64) ([]Link, error) {
	var r struct {
		Links []Link `json:"links"`
	}
	return r.Links, notFoundIsEmpty(c.api.Get(ctx, devicePath(id, "links"), nil, &r))
}

// Addresses lê os IPs do device.
func (c *Client) Addresses(ctx context.Context, id int64) ([]Address, error) {
	var r struct {
		Addresses []Address `json:"addresses"`
	}
	return r.Addresses, notFoundIsEmpty(c.api.Get(ctx, devicePath(id, "ip"), nil, &r))
}

// PortStack lê a hierarquia de portas do device.
func (c *Client) PortStack(ctx context.Context, id int64) ([]StackMapping, error) {
	var r struct {
		Mappings []StackMapping `json:"mappings"`
	}
	return r.Mappings, notFoundIsEmpty(c.api.Get(ctx, devicePath(id, "port_stack"), nil, &r))
}

// Inventory lê o inventário (ENTITY-MIB) do device.
func (c *Client) Inventory(ctx context.Context, id int64) ([]Inventory, error) {
	var r struct {
		Inventory []Inventory `json:"inventory"`
	}
	path := httpapi.Path("api", "v0", "inventory", strconv.FormatInt(id, 10), "all")
	return r.Inventory, notFoundIsEmpty(c.api.Get(ctx, path, nil, &r))
}

// notFoundIsEmpty: no LibreNMS, 404 em rota de lista quer dizer "nada
// encontrado" (README.md, particularidades).
func notFoundIsEmpty(err error) error {
	if httpapi.IsNotFound(err) {
		return nil
	}
	return err
}
