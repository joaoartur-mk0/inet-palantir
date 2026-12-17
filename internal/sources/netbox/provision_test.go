package netbox

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestDevicePorID(t *testing.T) {
	var query string
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("id") == "404" {
			_, _ = w.Write([]byte(`{"count":0,"results":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"count":1,"results":[{"id":42,"name":"SW-TESTE-01","status":{"value":"active"},
			"device_type":{"model":"S5720","manufacturer":{"name":"Huawei"}},"role":{"name":"SW"},"site":{"name":"POP"},
			"platform":{"slug":"huawei-vrp"},"primary_ip4":{"address":"192.0.2.10/24"},"tags":[{"slug":"monitorar"}],
			"custom_fields":{"credential_profile":"padrao","librenms_id":15}}]}`))
	}))
	d, err := s.Device(t.Context(), 42)
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Contains(t, query, "id=42")
	assert.Equal(t, "active", d.Status)
	assert.Equal(t, netip.MustParseAddr("192.0.2.10"), d.MgmtIP)
	assert.Equal(t, []string{model.TagMonitor}, d.Tags)
	assert.Equal(t, "padrao", d.CredentialProfile)
	assert.Equal(t, 15, d.IDs.LibreNMS)
	assert.Equal(t, 42, d.IDs.NetBox)

	d, err = s.Device(t.Context(), 404)
	require.NoError(t, err)
	assert.Nil(t, d, "excluído")
}

func TestR2_SetDeviceIDsDryRunNaoGrava(t *testing.T) {
	f := &fakeNetBox{t: t, patches: map[string][]byte{}}
	s := newStore(t, f)
	ids := model.ExternalIDs{LibreNMS: 101, NetdiscoIP: netip.MustParseAddr("192.0.2.10")}
	require.NoError(t, s.SetDeviceIDs(t.Context(), 42, ids, model.DryRun))
	assert.Zero(t, f.calls, "dry-run não chama a API")

	f.allowW = true
	require.NoError(t, s.SetDeviceIDs(t.Context(), 42, ids, model.Apply))
	var body map[string]map[string]any
	require.NoError(t, json.Unmarshal(f.patches["/api/dcim/devices/42/"], &body))
	assert.Equal(t, map[string]map[string]any{"custom_fields": {"librenms_id": float64(101), "netdisco_ip": "192.0.2.10"}}, body,
		"só os custom fields de vínculo, nada de nome, tags ou agrupamentos (R5)")

	f.calls = 0
	require.NoError(t, s.SetDeviceIDs(t.Context(), 42, model.ExternalIDs{}, model.Apply))
	assert.Zero(t, f.calls, "sem vínculo novo, sem PATCH")
}

func TestJournalDoDevice(t *testing.T) {
	var body map[string]any
	calls := 0
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/extras/journal-entries/", r.URL.Path)
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	require.NoError(t, s.Journal(t.Context(), 42, JournalInfo, "provisionado", model.DryRun))
	assert.Zero(t, calls, "dry-run não grava (R2)")
	require.NoError(t, s.Journal(t.Context(), 42, JournalWarning, "netdisco ainda não descobriu", model.Apply))
	assert.Equal(t, map[string]any{"assigned_object_type": "dcim.device", "assigned_object_id": float64(42), "kind": "warning", "comments": "netdisco ainda não descobriu"}, body)
}

func TestR4_ExclusaoDoDeviceNoNetBox(t *testing.T) {
	var reqs []string
	status := http.StatusNoContent
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		w.WriteHeader(status)
	}))
	require.NoError(t, s.DeleteDevice(t.Context(), 42, model.DryRun))
	assert.Empty(t, reqs, "dry-run não apaga (R2)")
	require.NoError(t, s.DeleteDevice(t.Context(), 42, model.Apply))
	assert.Equal(t, []string{"DELETE /api/dcim/devices/42/"}, reqs)
	status = http.StatusNotFound
	require.NoError(t, s.DeleteDevice(t.Context(), 42, model.Apply), "já apagado conta como apagado (R3)")
	status = http.StatusConflict
	require.Error(t, s.DeleteDevice(t.Context(), 42, model.Apply))
}

func TestDevicesWithIP(t *testing.T) {
	var query string
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":3,"results":[
			{"id":1,"address":"192.0.2.10/24","assigned_object_type":"dcim.interface","assigned_object":{"id":5,"name":"MEth0","device":{"id":11,"name":"X2"}}},
			{"id":2,"address":"192.0.2.10/32","assigned_object_type":"dcim.interface","assigned_object":{"id":6,"name":"Lo0","device":{"id":11,"name":"X2"}}},
			{"id":3,"address":"192.0.2.10/24","assigned_object_type":"virtualization.vminterface","assigned_object":{"id":7,"virtual_machine":{"id":3}}}]}`))
	}))
	ids, err := s.DevicesWithIP(t.Context(), netip.MustParseAddr("192.0.2.10"))
	require.NoError(t, err)
	assert.Contains(t, query, "address=192.0.2.10")
	assert.Equal(t, []int{11}, ids, "só interfaces de device")
}

func TestDevicesNamed(t *testing.T) {
	var query string
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":1,"results":[{"id":42,"name":"SW-X","device_type":{"id":1,"manufacturer":{"id":1,"name":"H","slug":"h"},"model":"M","slug":"m"},"role":{"id":1,"name":"S","slug":"s"},"site":{"id":1,"name":"P","slug":"p"},"status":{"value":"active","label":"Active"}}]}`))
	}))
	ids, err := s.DevicesNamed(t.Context(), "sw-x")
	require.NoError(t, err)
	assert.Contains(t, query, "name__ie=sw-x")
	assert.Equal(t, []int{42}, ids)
}
