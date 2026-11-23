package netbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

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
