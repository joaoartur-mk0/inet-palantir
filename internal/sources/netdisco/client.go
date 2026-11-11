package netdisco

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

// Rotas e campos: docs/apis/netdisco/README.md e respostas.md (Netdisco 2.117000).

// pageSize é o tamanho da página de search/device; maxPages limita a
// paginação para nunca virar laço sem fim (R12). O contrato não tem
// parâmetro de ordenação, e páginas sem ordem podem repetir ou pular um
// device; com 1000 por página, a rede inteira cabe numa página.
const (
	pageSize = 1000
	maxPages = 100
)

// Client lê a API do Netdisco. Só GET: nada é gravado (R2).
type Client struct {
	api    *httpapi.Client
	health *httpapi.Client // só para o Ping: não espera na fila das leituras
}

// NewClient cria o cliente com a chave de API (cabeçalho Authorization
// sem prefixo, como o Netdisco exige).
func NewClient(baseURL string, api config.API, token config.Secret) (*Client, error) {
	auth := func(h http.Header) { h.Set("Authorization", token.Reveal()) }
	c, err := httpapi.New("netdisco", baseURL, api, auth)
	if err != nil {
		return nil, err
	}
	// O /readyz não pode esperar na fila das leituras em andamento: cliente
	// próprio, uma requisição por vez.
	h, err := httpapi.New("netdisco", baseURL, config.API{Concurrency: 1, Timeout: api.Timeout}, auth)
	if err != nil {
		return nil, err
	}
	return &Client{api: c, health: h}, nil
}

// Ping faz uma leitura autenticada leve (GET /api/v1/statistics), para o /readyz.
func (c *Client) Ping(ctx context.Context) error {
	var v any
	return c.health.Get(ctx, "/api/v1/statistics", nil, &v)
}

// DeviceSummary é uma linha de search/device.
type DeviceSummary struct {
	IP     httpapi.Str `json:"ip"`
	Name   httpapi.Str `json:"name"`
	DNS    httpapi.Str `json:"dns"`
	OS     httpapi.Str `json:"os"`
	OSVer  httpapi.Str `json:"os_ver"`
	Vendor httpapi.Str `json:"vendor"`
	Model  httpapi.Str `json:"model"`
}

// Devices lista todos os devices, paginando.
func (c *Client) Devices(ctx context.Context) ([]DeviceSummary, error) {
	var all []DeviceSummary
	for page := range maxPages {
		q := url.Values{
			"limit":  {strconv.Itoa(pageSize)},
			"offset": {strconv.Itoa(page * pageSize)},
			"fields": {"ip,name,dns,os,os_ver,vendor,model"},
		}
		var batch []DeviceSummary
		// 404 aqui é URL base errada, não "nenhum device": erro da fonte.
		if err := c.api.Get(ctx, "/api/v1/search/device", q, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < pageSize {
			return dedupeByIP(all), nil
		}
	}
	return nil, fmt.Errorf("netdisco: search/device passou de %d páginas", maxPages)
}

// dedupeByIP: a paginação de search/device não garante ordem entre
// páginas, então o mesmo IP pode vir duas vezes; fica a primeira.
func dedupeByIP(ds []DeviceSummary) []DeviceSummary {
	seen := map[httpapi.Str]bool{}
	out := ds[:0]
	for _, d := range ds {
		if d.IP == "" || seen[d.IP] {
			continue
		}
		seen[d.IP] = true
		out = append(out, d)
	}
	return out
}

// Device é o detalhe de um device (object/device/{ip}).
type Device struct {
	IP          httpapi.Str `json:"ip"`
	Name        httpapi.Str `json:"name"`
	DNS         httpapi.Str `json:"dns"`
	Description httpapi.Str `json:"description"` // sysDescr
	Model       httpapi.Str `json:"model"`
	Vendor      httpapi.Str `json:"vendor"`
	OS          httpapi.Str `json:"os"`
	OSVer       httpapi.Str `json:"os_ver"`
	Serial      httpapi.Str `json:"serial"`
	Location    httpapi.Str `json:"location"`
}

// Port é uma linha de object/device/{ip}/ports.
type Port struct {
	Port       httpapi.Str  `json:"port"`  // nome da interface (nas OLTs ZTE, o ifIndex)
	Descr      httpapi.Str  `json:"descr"` // ifDescr
	Name       httpapi.Str  `json:"name"`  // descrição (ifAlias)
	Type       httpapi.Str  `json:"type"`
	Up         httpapi.Str  `json:"up"`
	UpAdmin    httpapi.Str  `json:"up_admin"`
	Speed      httpapi.Str  `json:"speed"` // texto: "100 Gbps"
	MTU        httpapi.Int  `json:"mtu"`
	MAC        httpapi.Str  `json:"mac"`
	IfIndex    httpapi.Int  `json:"ifindex"`
	PVID       httpapi.Int  `json:"pvid"`
	SlaveOf    httpapi.Str  `json:"slave_of"` // Eth-Trunk/bond a que pertence
	RemoteIP   httpapi.Str  `json:"remote_ip"`
	RemotePort httpapi.Str  `json:"remote_port"`
	RemoteID   httpapi.Str  `json:"remote_id"`
	RemoteDNS  httpapi.Str  `json:"remote_dns"`
	ManualTopo httpapi.Bool `json:"manual_topo"`
}

// PortVLAN é uma linha de object/device/{ip}/port_vlans.
type PortVLAN struct {
	Port   httpapi.Str  `json:"port"`
	VLAN   httpapi.Int  `json:"vlan"`
	Native httpapi.Bool `json:"native"`
}

// VLAN é uma linha de object/device/{ip}/vlans.
type VLAN struct {
	VLAN        httpapi.Int `json:"vlan"`
	Description httpapi.Str `json:"description"`
}

// DeviceIP é uma linha de object/device/{ip}/device_ips.
type DeviceIP struct {
	Alias  httpapi.Str `json:"alias"` // o endereço
	Subnet httpapi.Str `json:"subnet"`
	Port   httpapi.Str `json:"port"`
}

// Module é uma linha de object/device/{ip}/modules.
type Module struct {
	Class  httpapi.Str `json:"class"`
	Serial httpapi.Str `json:"serial"`
}

// Device lê o detalhe do device.
func (c *Client) Device(ctx context.Context, ip string) (*Device, error) {
	var d Device
	if err := c.api.Get(ctx, httpapi.Path("api", "v1", "object", "device", ip), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// Ports lê as portas do device.
func (c *Client) Ports(ctx context.Context, ip string) ([]Port, error) {
	return list[Port](ctx, c, ip, "ports")
}

// PortVLANs lê a VLAN de cada porta do device.
func (c *Client) PortVLANs(ctx context.Context, ip string) ([]PortVLAN, error) {
	return list[PortVLAN](ctx, c, ip, "port_vlans")
}

// VLANs lê as VLANs do device.
func (c *Client) VLANs(ctx context.Context, ip string) ([]VLAN, error) {
	return list[VLAN](ctx, c, ip, "vlans")
}

// DeviceIPs lê os IPs do device.
func (c *Client) DeviceIPs(ctx context.Context, ip string) ([]DeviceIP, error) {
	return list[DeviceIP](ctx, c, ip, "device_ips")
}

// Modules lê os módulos (inventário) do device.
func (c *Client) Modules(ctx context.Context, ip string) ([]Module, error) {
	return list[Module](ctx, c, ip, "modules")
}

// list lê uma rota de lista do device; 404 "Bad Device or Port" quer dizer
// "sem dado" (respostas.md).
func list[T any](ctx context.Context, c *Client, ip, what string) ([]T, error) {
	var out []T
	err := c.api.Get(ctx, httpapi.Path("api", "v1", "object", "device", ip, what), nil, &out)
	if httpapi.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
