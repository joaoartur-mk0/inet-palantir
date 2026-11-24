package netbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// Device lê um device pelo id para o provisionamento (0.4). Devolve nil,
// nil quando o device não existe mais.
func (s *Store) Device(ctx context.Context, id int) (*model.Device, error) {
	ids := []int64{int64(id)}
	limit := 1
	r, err := s.api.DcimDevicesListWithResponse(ctx, &nbapi.DcimDevicesListParams{Id: &ids, Limit: &limit})
	if err != nil {
		return nil, fmt.Errorf("netbox: GET /api/dcim/devices/?id=%d: %w", id, err)
	}
	if r.StatusCode() != http.StatusOK || r.JSON200 == nil {
		return nil, statusError(fmt.Sprintf("GET /api/dcim/devices/?id=%d", id), r.StatusCode(), r.Body)
	}
	if len(r.JSON200.Results) == 0 {
		return nil, nil
	}
	d, ok := device(r.JSON200.Results[0])
	if !ok {
		return nil, fmt.Errorf("netbox: device %d sem nome", id)
	}
	return &d, nil
}

// SetDeviceIDs grava no device os custom fields librenms_id e netdisco_ip
// preenchidos em ids; os outros custom fields não mudam (o NetBox mescla
// custom_fields no PATCH). Em dry-run, não chama a API (R2).
func (s *Store) SetDeviceIDs(ctx context.Context, id int, ids model.ExternalIDs, mode model.Mode) error {
	cf := map[string]any{}
	if ids.LibreNMS != 0 {
		cf[model.FieldLibreNMSID] = ids.LibreNMS
	}
	if ids.NetdiscoIP.IsValid() {
		cf[model.FieldNetdiscoIP] = ids.NetdiscoIP.String()
	}
	if len(cf) == 0 || mode != model.Apply {
		return nil
	}
	raw, err := json.Marshal(map[string]any{"custom_fields": cf})
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/dcim/devices/%d/", id)
	status, body, err := send(s.api.DcimDevicesPartialUpdateWithBody(ctx, int64(id), jsonContentType, bytes.NewReader(raw))) //nolint:bodyclose // send fecha o corpo
	if err != nil {
		return fmt.Errorf("netbox: PATCH %s: %w", path, err)
	}
	if status != http.StatusOK {
		return statusError("PATCH "+path, status, body)
	}
	return nil
}

// Tipos de registro do journal do NetBox.
const (
	JournalInfo    = "info"
	JournalWarning = "warning"
)

// Journal registra uma mensagem no journal do device
// (POST /api/extras/journal-entries/). Em dry-run, não chama a API (R2).
func (s *Store) Journal(ctx context.Context, deviceID int, kind, msg string, mode model.Mode) error {
	if mode != model.Apply {
		return nil
	}
	raw, err := json.Marshal(map[string]any{
		"assigned_object_type": "dcim.device",
		"assigned_object_id":   deviceID,
		"kind":                 kind,
		"comments":             msg,
	})
	if err != nil {
		return err
	}
	const path = "/api/extras/journal-entries/"
	status, body, err := send(s.api.ExtrasJournalEntriesCreateWithBody(ctx, jsonContentType, bytes.NewReader(raw))) //nolint:bodyclose // send fecha o corpo
	if err != nil {
		return fmt.Errorf("netbox: POST %s: %w", path, err)
	}
	if status != http.StatusCreated {
		return statusError("POST "+path, status, body)
	}
	return nil
}

// DevicesWithIP devolve quem usa o IP no NetBox
// (GET /api/ipam/ip-addresses/?address=<ip>, qualquer máscara, todas as
// páginas): o id do device de cada interface com o IP e 0 para o IP em
// outro objeto (interface de VM, grupo FHRP). Usado antes de desativar ou
// remover: o IP de um device excluído pode já estar em uso. IP cadastrado
// sem atribuição não conta.
func (s *Store) DevicesWithIP(ctx context.Context, ip netip.Addr) ([]int, error) {
	addr := []string{ip.Unmap().String()}
	op := "/api/ipam/ip-addresses/?address=" + addr[0]
	ips, err := pages(ctx, op, func(ctx context.Context, limit, offset int) (listPage[nbapi.IPAddress], error) {
		r, err := s.api.IpamIpAddressesListWithResponse(ctx, &nbapi.IpamIpAddressesListParams{Address: &addr, Limit: &limit, Offset: &offset})
		if err != nil {
			return listPage[nbapi.IPAddress]{}, err
		}
		if r.JSON200 == nil {
			return page[nbapi.IPAddress](r.StatusCode(), r.Body, nil), nil
		}
		return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
	})
	if err != nil {
		return nil, err
	}
	var ids []int
	add := func(id int) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, a := range ips {
		switch deref(a.AssignedObjectType) {
		case "":
		case "dcim.interface":
			obj, _ := a.AssignedObject.(map[string]any)
			dev, _ := obj["device"].(map[string]any)
			if id, ok := dev["id"].(float64); ok && id > 0 {
				add(int(id))
			}
		default:
			add(0)
		}
	}
	return ids, nil
}
