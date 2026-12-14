package provision

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

type fakeInventory struct {
	rows  map[int]Inventory
	saved []Inventory
}

func (f *fakeInventory) SaveInventory(_ context.Context, inv Inventory) (InventoryChange, error) {
	if f.rows == nil {
		f.rows = map[int]Inventory{}
	}
	prev := f.rows[inv.NetBoxID].State
	f.rows[inv.NetBoxID] = inv
	f.saved = append(f.saved, inv)
	return InventoryChange{Previous: prev}, nil
}

func inventoried(w *fakeWorld) (*Service, *fakeInventory) {
	inv := &fakeInventory{}
	svc := w.service()
	svc.Inventory = inv
	return svc, inv
}

func TestClassifica(t *testing.T) {
	cases := []struct {
		name     string
		d        *model.Device
		libre    LibreNMSState
		nd       bool
		blocked  []string
		failures []string
		mode     model.Mode
		want     string
	}{
		{"excluído", nil, LibreNMSAbsent, false, nil, nil, model.Apply, StateDeleted},
		{"saindo", with(func(d *model.Device) { d.Status = StatusDecommissioning }), LibreNMSDisabled, true, nil, nil, model.Apply, StateLeaving},
		{"planned", with(func(d *model.Device) { d.Status = "planned" }), LibreNMSAbsent, false, nil, nil, model.Apply, StateInactive},
		{"sem monitorar", with(func(d *model.Device) { d.Tags = nil; d.Platform = "" }), LibreNMSAbsent, false, nil, nil, model.Apply, StateUnmonitored},
		{"sem platform", with(func(d *model.Device) { d.Platform = "" }), LibreNMSAbsent, false, nil, nil, model.Apply, StateBlocked},
		{"nas duas", deviceOK(), LibreNMSActive, true, nil, nil, model.Apply, StateProvisioned},
		{"desativado no librenms", deviceOK(), LibreNMSDisabled, true, nil, nil, model.Apply, StateWaiting},
		{"falhou", deviceOK(), LibreNMSActive, false, nil, []string{"netdisco: fora"}, model.Apply, StateFailed},
		{"recusado", deviceOK(), LibreNMSAbsent, true, []string{"librenms: snmp sem resposta"}, nil, model.Apply, StateBlocked},
		{"dry-run", deviceOK(), LibreNMSAbsent, false, nil, nil, model.DryRun, StateDryRun},
		{"aguardando o netdisco", deviceOK(), LibreNMSActive, false, nil, nil, model.Apply, StateWaiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, reasons := classify(c.d, c.libre, c.nd, c.blocked, c.failures, c.mode)
			assert.Equal(t, c.want, got)
			if got == StateBlocked || got == StateFailed || got == StateWaiting || got == StateDryRun {
				assert.NotEmpty(t, reasons, "estado sem provisionar sempre diz o porquê")
			}
		})
	}
}

func TestR7_InventarioMostraOBloqueado(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = with(func(d *model.Device) { d.MgmtIP = netip.Addr{} })
	svc, inv := inventoried(w)
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	got := inv.rows[42]
	assert.Equal(t, StateBlocked, got.State)
	assert.Equal(t, []string{"sem IP primário"}, got.Reasons)
	assert.True(t, got.Attempted)
}

func TestInventarioAcompanhaOProvisionamento(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc, inv := inventoried(w)
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, StateWaiting, inv.rows[42].State, "cadastrado no LibreNMS, descoberta pedida")
	assert.Equal(t, LibreNMSActive, inv.rows[42].LibreNMS)
	assert.Equal(t, 101, inv.rows[42].LibreNMSID)
	assert.Contains(t, inv.rows[42].Reasons, "Netdisco: ainda não descobriu")

	// O Netdisco descobriu: a próxima execução vê as duas.
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, StateProvisioned, inv.rows[42].State)
	assert.Empty(t, inv.rows[42].Reasons)
}

func TestInventarioFalhaEDryRun(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	w.failND = errors.New("fila do netdisco fora")
	svc, inv := inventoried(w)
	_, err := svc.Provision(t.Context(), 42, nil)
	require.Error(t, err)
	assert.Equal(t, StateFailed, inv.rows[42].State)
	assert.Contains(t, inv.rows[42].Reasons[0], "fila do netdisco fora")

	d := newWorld(t, model.DryRun)
	d.devices[42] = deviceOK()
	svc, inv = inventoried(d)
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, StateDryRun, inv.rows[42].State, "dry-run não finge que cadastrou (R2)")
	assert.Equal(t, LibreNMSAbsent, inv.rows[42].LibreNMS)
}

func TestInventarioSemTagMonitorar(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = with(func(d *model.Device) { d.Tags = nil })
	svc, inv := inventoried(w)
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, StateUnmonitored, inv.rows[42].State)
	assert.False(t, inv.rows[42].Monitored)
	assert.Empty(t, w.calls, "nada vai às ferramentas")
}

func TestClassificaAFrota(t *testing.T) {
	ok := deviceOK()
	falta := with(func(d *model.Device) { d.IDs.NetBox = 43; d.MgmtIP = netip.MustParseAddr("192.0.2.11") })
	semTag := with(func(d *model.Device) { d.IDs.NetBox = 44; d.Tags = nil })
	libre := &model.Observation{Devices: []model.Device{{MgmtIP: ok.MgmtIP}}}
	nd := &model.Observation{Devices: []model.Device{{MgmtIP: ok.MgmtIP}, {MgmtIP: falta.MgmtIP}}}
	out := Classify([]model.Device{*semTag, *falta, *ok}, libre, nd, model.Apply)
	require.Len(t, out, 3)
	assert.Equal(t, 42, out[0].NetBoxID)
	assert.Equal(t, StateProvisioned, out[0].State)
	assert.True(t, out[0].Overwrite)
	assert.Equal(t, StateWaiting, out[1].State)
	assert.False(t, out[1].Overwrite, "falta numa ferramenta: o motivo é do provision_device")
	assert.Equal(t, []string{"LibreNMS: ausente"}, out[1].Reasons)
	assert.Equal(t, StateUnmonitored, out[2].State)
	assert.False(t, out[2].Attempted)
}
