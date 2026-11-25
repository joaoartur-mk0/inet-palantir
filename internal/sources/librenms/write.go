package librenms

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

// Gravações do MonitorRegistry (0.4): add_device, update_device_field e
// del_device (docs/apis/librenms/README.md). Todas recebem Mode: em dry-run
// nada é enviado (R2). force_add nunca é usado: device que não responde ao
// SNMP é recusado pelo LibreNMS e vira erro, não cadastro forçado.

// ErrRejected indica que o LibreNMS recusou o cadastro com uma mensagem
// (SNMP sem resposta, device duplicado): repetir na hora não adianta.
var ErrRejected = errors.New("librenms recusou o cadastro")

// ErrSNMPVersion indica versão SNMP sem suporte no cadastro (só v1 e v2c,
// com community).
var ErrSNMPVersion = errors.New("versão snmp sem suporte (v1 ou v2c)")

// DeviceByID lê um device pelo device_id; nil, nil se não existe (404).
func (c *Client) DeviceByID(ctx context.Context, id int) (*Device, error) {
	return c.getDevice(ctx, strconv.Itoa(id))
}

// DeviceByIP acha o device cadastrado com o IP como hostname (como o
// Palantir cadastra) ou, se não houver, o único device cujo IP de
// gerência (campo ip) é esse IP, buscado por list_devices type=ipv4/ipv6.
// Um IP que aparece só numa interface de outro device, ou em mais de um
// device, não serve: o resultado vira alvo de desativação e remoção.
// nil, nil quando não acha.
func (c *Client) DeviceByIP(ctx context.Context, ip netip.Addr) (*Device, error) {
	ip = ip.Unmap()
	d, err := c.getDevice(ctx, ip.String())
	if d != nil || err != nil {
		return d, err
	}
	typ := "ipv4"
	if ip.Is6() {
		typ = "ipv6"
	}
	var r struct {
		Devices []Device `json:"devices"`
	}
	if err := notFoundIsEmpty(c.api.Get(ctx, "/api/v0/devices", url.Values{"type": {typ}, "query": {ip.String()}}, &r)); err != nil {
		return nil, err
	}
	var found *Device
	for i := range r.Devices {
		if a, err := netip.ParseAddr(string(r.Devices[i].IP)); err == nil && a.Unmap() == ip {
			if found != nil && found.ID != r.Devices[i].ID {
				return nil, nil // ambíguo: devices diferentes
			}
			found = &r.Devices[i]
		}
	}
	return found, nil
}

func (c *Client) getDevice(ctx context.Context, hostname string) (*Device, error) {
	var r struct {
		Devices []Device `json:"devices"`
	}
	err := c.api.Get(ctx, httpapi.Path("api", "v0", "devices", hostname), nil, &r)
	if httpapi.IsNotFound(err) || (err == nil && len(r.Devices) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r.Devices[0], nil
}

// AddDevice cadastra o device pelo IP de gerência, com o nome do NetBox
// como nome de exibição e o site como localização (o NetBox vale mais que
// o sysLocation). Devolve o device_id; em dry-run, 0 sem chamar a API.
func (c *Client) AddDevice(ctx context.Context, d model.Device, snmp config.SNMPCredential, mode model.Mode) (int, error) {
	ver := strings.ToLower(strings.TrimSpace(snmp.Version))
	if ver == "" {
		ver = "v2c"
	}
	if ver != "v1" && ver != "v2c" {
		return 0, fmt.Errorf("%w: %q", ErrSNMPVersion, snmp.Version)
	}
	if snmp.Community.IsZero() {
		return 0, errors.New("librenms: credential_profile sem community")
	}
	if !d.MgmtIP.IsValid() {
		return 0, errors.New("librenms: device sem IP de gerência")
	}
	if mode != model.Apply {
		return 0, nil
	}
	body := map[string]any{
		"hostname":         d.MgmtIP.Unmap().String(),
		"snmpver":          ver,
		"community":        snmp.Community.Reveal(),
		"display_template": d.Name,
	}
	if d.Site != "" {
		body["location"] = d.Site
		body["override_sysLocation"] = true
	}
	var r struct {
		Devices []Device `json:"devices"`
	}
	if err := c.api.Send(ctx, http.MethodPost, "/api/v0/devices", body, &r); err != nil {
		if se, ok := errors.AsType[*httpapi.StatusError](err); ok && rejected(se) {
			// Tira a community da mensagem sem perder o ErrRejected.
			return 0, fmt.Errorf("%w: %s", ErrRejected, redactText(se.Message, snmp.Community))
		}
		return 0, redact(err, snmp.Community)
	}
	if len(r.Devices) == 0 || r.Devices[0].ID <= 0 {
		return 0, errors.New("librenms: add_device respondeu sem device_id")
	}
	return int(r.Devices[0].ID), nil
}

// refusalHints são trechos das mensagens com que o add_device recusa um
// device (SNMP sem resposta, sem ping, já cadastrado). Um 500 sem eles é
// falha do LibreNMS e o job tenta de novo.
var refusalHints = []string{"snmp", "ping", "could not connect", "already", "duplicate", "exists"}

func rejected(se *httpapi.StatusError) bool {
	if se.Message == "" {
		return false
	}
	switch se.Status {
	case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
		return true
	case http.StatusInternalServerError:
		msg := strings.ToLower(se.Message)
		return slices.ContainsFunc(refusalHints, func(h string) bool { return strings.Contains(msg, h) })
	}
	return false
}

// SetDisabled liga ou desliga a coluna disabled do device
// (update_device_field). Em dry-run, não chama a API.
func (c *Client) SetDisabled(ctx context.Context, id int, disabled bool, mode model.Mode) error {
	if id <= 0 {
		return errors.New("librenms: device sem device_id")
	}
	if mode != model.Apply {
		return nil
	}
	data := 0
	if disabled {
		data = 1
	}
	return c.api.Send(ctx, http.MethodPatch, devicePath(int64(id)), map[string]any{"field": "disabled", "data": data}, nil)
}

// DeleteDevice remove o device (del_device), só depois da carência (R8,
// conferida por quem chama). Já removido (404) não é erro (R3). Em
// dry-run, não chama a API.
func (c *Client) DeleteDevice(ctx context.Context, id int, mode model.Mode) error {
	if id <= 0 {
		return errors.New("librenms: device sem device_id")
	}
	if mode != model.Apply {
		return nil
	}
	err := c.api.Send(ctx, http.MethodDelete, devicePath(int64(id)), nil, nil)
	if httpapi.IsNotFound(err) {
		return nil
	}
	return err
}

// redact tira o segredo do texto do erro (R10): a mensagem do LibreNMS não
// deveria repetir a community, mas não se confia nisso.
func redactText(msg string, s config.Secret) string {
	if v := s.Reveal(); v != "" {
		return strings.ReplaceAll(msg, v, "[segredo]")
	}
	return msg
}

func redact(err error, s config.Secret) error {
	v := s.Reveal()
	if err == nil || v == "" || !strings.Contains(err.Error(), v) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), v, "[segredo]"))
}
