package provision

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

type fakeInventory struct {
	rows     map[int]Inventory
	saved    []Inventory
	attempts map[int]int
	retryAt  map[int]time.Time
}

func (f *fakeInventory) ScheduleRetry(_ context.Context, id int, at time.Time) error {
	if f.retryAt == nil {
		f.retryAt = map[int]time.Time{}
	}
	f.retryAt[id] = at
	return nil
}

func (f *fakeInventory) SaveInventory(_ context.Context, inv Inventory) (InventoryChange, error) {
	if f.rows == nil {
		f.rows = map[int]Inventory{}
	}
	if f.attempts == nil {
		f.attempts = map[int]int{}
	}
	prev := f.rows[inv.NetBoxID].State
	f.rows[inv.NetBoxID] = inv
	f.saved = append(f.saved, inv)
	if retry := inv.State == StateWaiting || inv.State == StateFailed || inv.State == StateBlocked; retry && inv.Attempted {
		f.attempts[inv.NetBoxID]++
	} else if !retry {
		f.attempts[inv.NetBoxID] = 0
	}
	delete(f.retryAt, inv.NetBoxID)
	return InventoryChange{Previous: prev, Attempts: f.attempts[inv.NetBoxID]}, nil
}

func (f *fakeInventory) LastInventory(_ context.Context, id int) (string, string, error) {
	r := f.rows[id]
	return r.State, r.NetdiscoJob, nil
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
			got, reasons, _ := classify(c.d, c.libre, c.nd, c.blocked, c.failures, c.mode)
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

func TestRetryDelayCresce(t *testing.T) {
	assert.Equal(t, 5*time.Minute, RetryDelay(1, 6*time.Hour))
	assert.Equal(t, 15*time.Minute, RetryDelay(2, 6*time.Hour))
	assert.Equal(t, time.Hour, RetryDelay(3, 6*time.Hour))
	assert.Equal(t, 6*time.Hour, RetryDelay(4, 6*time.Hour))
	assert.Equal(t, 6*time.Hour, RetryDelay(400, 6*time.Hour), "sem limite de tentativas")
	assert.Equal(t, 30*time.Minute, RetryDelay(3, 30*time.Minute), "retry_max manda")
	assert.Equal(t, 30*time.Minute, RetryDelay(0, 30*time.Minute))
}

func TestR12_TentativaAgendadaComIntervalo(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc, inv := inventoried(w)
	svc.RetryMax = 2 * time.Hour
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, w.clock.Add(5*time.Minute), inv.retryAt[42], "aguardando o Netdisco: tenta de novo em 5 min")

	// Bloqueado pelo R7 não volta sozinho: espera o cadastro mudar.
	w.devices[43] = with(func(d *model.Device) { d.IDs.NetBox = 43; d.Platform = "" })
	_, err = svc.Provision(t.Context(), 43, nil)
	require.NoError(t, err)
	_, agendado := inv.retryAt[43]
	assert.False(t, agendado)

	// Provisionado: nada agendado.
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, StateProvisioned, inv.rows[42].State)
	_, agendado = inv.retryAt[42]
	assert.False(t, agendado)
}

type watchedTopology struct {
	topology
	status, log string
}

func (w watchedTopology) LastDiscover(context.Context, netip.Addr) (string, string, error) {
	return w.status, w.log, nil
}

func TestNetdiscoConferidoDeVerdade(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	w.libre[101] = false // ativo
	w.libreIP[deviceOK().MgmtIP] = 101
	w.nbIDs[42] = model.ExternalIDs{LibreNMS: 101}
	w.devices[42].IDs.LibreNMS = 101
	svc, inv := inventoried(w)

	// Discover ainda na fila: não pede outro.
	svc.Topology = watchedTopology{topology: topology{w}, status: "queued"}
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "netdisco.EnsureDiscovered(apply)")
	assert.Equal(t, StateWaiting, inv.rows[42].State)
	assert.Equal(t, "queued", inv.rows[42].NetdiscoJob)

	// Terminou sem descobrir: pendência, bloqueado por ferramenta (volta
	// no retry) e o discover é pedido de novo.
	svc.Topology = watchedTopology{topology: topology{w}, status: "error", log: "snmp: sem resposta de 192.0.2.10"}
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.calls, "netdisco.EnsureDiscovered(apply)")
	assert.Equal(t, StateBlocked, inv.rows[42].State)
	assert.True(t, inv.rows[42].Retry)
	assert.Contains(t, inv.rows[42].Reasons[0], "sem resposta")
	_, aberta := w.pending[PendingNetdiscoNotDiscovered+"|"+pendingKey(42)]
	assert.True(t, aberta, "pendência %s aberta: %v", PendingNetdiscoNotDiscovered, w.pending)

	// O Netdisco conheceu: a pendência fecha.
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, StateProvisioned, inv.rows[42].State)
	_, aberta = w.pending[PendingNetdiscoNotDiscovered+"|"+pendingKey(42)]
	assert.False(t, aberta)
}

func TestDiscoverAntigoNaoBloqueia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc, inv := inventoried(w)
	// O último discover do IP terminou antes de o Palantir pedir algum
	// (device removido do Netdisco e de volta): só pede outro.
	svc.Topology = watchedTopology{topology: topology{w}, status: "done"}
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.calls, "netdisco.EnsureDiscovered(apply)")
	assert.NotEqual(t, StateBlocked, inv.rows[42].State)
	assert.Equal(t, DiscoverRequested, inv.rows[42].NetdiscoJob)
	_, aberta := w.pending[PendingNetdiscoNotDiscovered+"|"+pendingKey(42)]
	assert.False(t, aberta, "sem pendência para um discover que o Palantir não pediu")
}

func TestNetdiscoSemDescobrirNaoOscila(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	ip := deviceOK().MgmtIP
	svc, inv := inventoried(w)
	var avisos []string
	svc.OnInventory = func(_ context.Context, i Inventory, ch InventoryChange) {
		if msg, ok := InventoryMessage(i, ch); ok {
			avisos = append(avisos, msg)
		}
	}
	tentar := func(status string) {
		t.Helper()
		svc.Topology = watchedTopology{topology: topology{w}, status: status}
		_, err := svc.Provision(t.Context(), 42, nil)
		require.NoError(t, err)
		delete(w.nd, ip) // o Netdisco nunca chega a conhecer o device
	}
	tentar("")       // pede o discover
	tentar("queued") // na fila
	tentar("error")  // terminou sem descobrir: bloqueado
	require.Equal(t, StateBlocked, inv.rows[42].State)
	tentar("queued") // novo discover na fila: continua bloqueado
	assert.Equal(t, StateBlocked, inv.rows[42].State)
	assert.Contains(t, inv.rows[42].Reasons[len(inv.rows[42].Reasons)-1], "novo discover na fila")
	tentar("error")
	assert.Equal(t, StateBlocked, inv.rows[42].State)
	assert.Len(t, avisos, 1, "um aviso só, na entrada em bloqueado: %v", avisos)
	assert.Equal(t, 5, inv.attempts[42], "bloqueado por ferramenta também conta tentativa (intervalo crescente)")
}

func TestAvisoDeTrocaDeEstado(t *testing.T) {
	inv := Inventory{Name: "SW-01", IP: netip.MustParseAddr("192.0.2.10"), State: StateFailed, Reasons: []string{"netdisco: fora"}, Retry: true}
	msg, ok := InventoryMessage(inv, InventoryChange{Previous: StateWaiting, Attempts: 3})
	require.True(t, ok)
	assert.Contains(t, msg, "SW-01 (192.0.2.10) não foi provisionado: falhou (tentativa 3)")
	assert.Contains(t, msg, "netdisco: fora")
	assert.Contains(t, msg, "tenta de novo sozinho")

	_, ok = InventoryMessage(inv, InventoryChange{Previous: StateBlocked})
	assert.False(t, ok, "de um problema para outro não repete o aviso")
	inv.State = StateProvisioned
	msg, ok = InventoryMessage(inv, InventoryChange{Previous: StateFailed})
	require.True(t, ok)
	assert.Contains(t, msg, "voltou a provisionado")
	_, ok = InventoryMessage(inv, InventoryChange{Previous: StateWaiting})
	assert.False(t, ok, "o primeiro cadastro é do post_provision_check")
	_, ok = InventoryMessage(inv, InventoryChange{Previous: StateProvisioned})
	assert.False(t, ok)
}
