package provision

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// fakeWorld simula o NetBox, o LibreNMS, o Netdisco e o banco. Em dry-run,
// qualquer chamada de gravação com mode apply falha o teste (R2).
type fakeWorld struct {
	t       *testing.T
	mode    model.Mode
	devices map[int]*model.Device
	// LibreNMS: id -> desativado
	libre   map[int]bool
	libreIP map[netip.Addr]int
	nextID  int
	nd      map[netip.Addr]bool
	calls   []string
	logs    []LogEntry
	pending map[string]any
	ids     map[string]model.ExternalIDs
	nbIDs   map[int]model.ExternalIDs
	failND  error
}

func newWorld(t *testing.T, mode model.Mode) *fakeWorld {
	return &fakeWorld{t: t, mode: mode, devices: map[int]*model.Device{}, libre: map[int]bool{}, libreIP: map[netip.Addr]int{},
		nextID: 100, nd: map[netip.Addr]bool{}, pending: map[string]any{}, ids: map[string]model.ExternalIDs{}, nbIDs: map[int]model.ExternalIDs{}}
}

func (w *fakeWorld) write(op string, mode model.Mode) bool {
	w.t.Helper()
	require.Equal(w.t, w.mode, mode, "%s recebeu o mode do serviço", op)
	w.calls = append(w.calls, fmt.Sprintf("%s(%s)", op, mode))
	return mode == model.Apply
}

func (w *fakeWorld) Device(_ context.Context, id int) (*model.Device, error) {
	d, ok := w.devices[id]
	if !ok {
		return nil, nil
	}
	c := *d
	return &c, nil
}

func (w *fakeWorld) SetDeviceIDs(_ context.Context, id int, ids model.ExternalIDs, mode model.Mode) error {
	if w.write("netbox.SetDeviceIDs", mode) {
		w.nbIDs[id] = ids
		if d := w.devices[id]; d != nil {
			if ids.LibreNMS != 0 {
				d.IDs.LibreNMS = ids.LibreNMS
			}
			if ids.NetdiscoIP.IsValid() {
				d.IDs.NetdiscoIP = ids.NetdiscoIP
			}
		}
	}
	return nil
}

func (w *fakeWorld) Lookup(_ context.Context, id int, ip netip.Addr) (LibreNMSState, int, error) {
	if id == 0 {
		id = w.libreIP[ip]
	}
	dis, ok := w.libre[id]
	switch {
	case !ok:
		return LibreNMSAbsent, 0, nil
	case dis:
		return LibreNMSDisabled, id, nil
	}
	return LibreNMSActive, id, nil
}

func (w *fakeWorld) Ensure(_ context.Context, d model.Device, snmp config.SNMPCredential, mode model.Mode) (int, error) {
	require.False(w.t, snmp.Community.IsZero(), "community do perfil")
	if !w.write("librenms.Ensure", mode) {
		return 0, nil
	}
	w.nextID++
	w.libre[w.nextID] = false
	w.libreIP[d.MgmtIP] = w.nextID
	return w.nextID, nil
}

func (w *fakeWorld) Enable(_ context.Context, id int, mode model.Mode) error {
	if w.write("librenms.Enable", mode) {
		w.libre[id] = false
	}
	return nil
}

func (w *fakeWorld) Disable(_ context.Context, id int, mode model.Mode) error {
	if w.write("librenms.Disable", mode) {
		w.libre[id] = true
	}
	return nil
}

func (w *fakeWorld) Remove(_ context.Context, id int, mode model.Mode) error {
	if w.write("librenms.Remove", mode) {
		delete(w.libre, id)
	}
	return nil
}

func (w *fakeWorld) Known(_ context.Context, ip netip.Addr) (bool, error) { return w.nd[ip], nil }

func (w *fakeWorld) EnsureDiscovered(_ context.Context, ip netip.Addr, mode model.Mode) error {
	if w.failND != nil {
		return w.failND
	}
	if w.write("netdisco.EnsureDiscovered", mode) {
		w.nd[ip] = true
	}
	return nil
}

func (w *fakeWorld) LogAction(_ context.Context, e LogEntry) error {
	w.logs = append(w.logs, e)
	return nil
}

func (w *fakeWorld) OpenPending(_ context.Context, kind, key string, detail any) error {
	w.pending[kind+"|"+key] = detail
	return nil
}

func (w *fakeWorld) ResolvePending(_ context.Context, kind, key string) error {
	delete(w.pending, kind+"|"+key)
	return nil
}

func (w *fakeWorld) SaveIDs(_ context.Context, name string, ids model.ExternalIDs) error {
	w.ids[name] = ids
	return nil
}

func (w *fakeWorld) IDsByNetBoxID(_ context.Context, id int) (string, model.ExternalIDs, bool, error) {
	for name, ids := range w.ids {
		if ids.NetBox == id {
			return name, ids, true, nil
		}
	}
	return "", model.ExternalIDs{}, false, nil
}

// topology junta Known/EnsureDiscovered com o Remove do Netdisco (o
// Remove do fakeWorld é o do LibreNMS).
type topology struct{ w *fakeWorld }

func (t topology) Known(ctx context.Context, ip netip.Addr) (bool, error) { return t.w.Known(ctx, ip) }
func (t topology) EnsureDiscovered(ctx context.Context, ip netip.Addr, mode model.Mode) error {
	return t.w.EnsureDiscovered(ctx, ip, mode)
}
func (t topology) Remove(_ context.Context, ip netip.Addr, mode model.Mode) error {
	if t.w.write("netdisco.Remove", mode) {
		delete(t.w.nd, ip)
	}
	return nil
}

func (w *fakeWorld) service() *Service {
	return &Service{
		NetBox: w, Monitor: w, Topology: topology{w}, Rec: w, Mode: w.mode,
		Profiles: map[string]config.CredentialProfile{"padrao": {SNMP: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret("comunidade-de-teste")}}},
		Log:      slog.New(slog.DiscardHandler),
	}
}

func TestProvisionCadastraDescobreEGravaVinculos(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	out, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.Provisioned)
	assert.False(t, out.ScheduleRemoval)
	assert.Equal(t, []string{"librenms.Ensure(apply)", "netdisco.EnsureDiscovered(apply)", "netbox.SetDeviceIDs(apply)"}, w.calls)
	ip := netip.MustParseAddr("192.0.2.10")
	assert.Equal(t, model.ExternalIDs{LibreNMS: 101, NetdiscoIP: ip}, w.nbIDs[42])
	assert.Equal(t, model.ExternalIDs{NetBox: 42, LibreNMS: 101, NetdiscoIP: ip}, w.ids["SW-TESTE-01"], "id_map")
	require.Len(t, w.logs, 2)
	assert.Equal(t, ResultOK, w.logs[0].Result)
	assert.Equal(t, 101, w.logs[0].Detail["librenms_id"])
}

func TestR3_ProvisionDeNovoNaoMudaNada(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	n := len(w.calls)
	out, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Len(t, w.calls, n, "segunda execução não grava nada")
	assert.False(t, out.Provisioned)
}

func TestR2_ProvisionDryRunNaoGravaNada(t *testing.T) {
	w := newWorld(t, model.DryRun)
	w.devices[42] = deviceOK()
	out, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.False(t, out.Provisioned, "sem post_provision_check em dry-run")
	assert.Empty(t, w.libre)
	assert.Empty(t, w.nd)
	assert.Empty(t, w.ids, "id_map só em apply")
	for _, l := range w.logs {
		assert.Equal(t, ResultSkipped, l.Result)
		assert.Equal(t, model.DryRun, l.Mode)
	}
	assert.Len(t, w.logs, 2, "dry-run registra a intenção")
}

func TestR7_DeviceSemPrerequisitoViraPendenciaEFechaDepois(t *testing.T) {
	w := newWorld(t, model.Apply)
	d := deviceOK()
	d.Tags = nil
	w.devices[42] = d
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Empty(t, w.calls)
	require.Contains(t, w.pending, PendingBlocked+"|SW-TESTE-01")

	w.devices[42].Tags = []string{model.TagMonitor}
	_, err = w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingBlocked+"|SW-TESTE-01", "resolvida quando o device fica completo")
}

func TestR8_DecommissioningDesativaJaERemoveDepois(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)

	w.devices[42].Status = StatusDecommissioning
	w.calls = nil
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.ScheduleRemoval)
	assert.Equal(t, []string{"librenms.Disable(apply)"}, w.calls, "desativa, não remove")
	assert.True(t, w.libre[101])

	w.calls = nil
	require.NoError(t, svc.Remove(t.Context(), 42, nil))
	assert.Equal(t, []string{"librenms.Remove(apply)", "netdisco.Remove(apply)"}, w.calls)
	assert.Empty(t, w.libre)
	assert.Empty(t, w.nd)
}

func TestR8_VoltouParaActiveNaCarenciaNaoRemove(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.calls = nil
	require.NoError(t, svc.Remove(t.Context(), 42, nil))
	assert.Empty(t, w.calls)
}

func TestDeviceExcluidoUsaOUltimoEstadoOuOIDMap(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	delete(w.devices, 42)

	// Sem o payload do webhook: acha pelo id_map.
	w.calls = nil
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.ScheduleRemoval)
	assert.Equal(t, []string{"librenms.Disable(apply)"}, w.calls)
	require.NoError(t, svc.Remove(t.Context(), 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10")}))
	assert.Empty(t, w.libre)
	assert.Empty(t, w.nd)

	// Excluído e desconhecido: nada a fazer.
	w.calls = nil
	out, err = svc.Provision(t.Context(), 77, nil)
	require.NoError(t, err)
	assert.Equal(t, Outcome{}, out)
	assert.Empty(t, w.calls)
}

func TestProvisionAprendeVinculoDeDeviceJaMonitorado(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[7], w.libreIP[ip], w.nd[ip] = false, 7, true
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"netbox.SetDeviceIDs(apply)"}, w.calls, "não cadastra de novo; só grava o librenms_id")
	assert.Equal(t, 7, w.nbIDs[42].LibreNMS)
}

func TestFalhaNumaFerramentaNaoImpedeAOutra(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	w.failND = errors.New("fila do netdisco fora")
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.Error(t, err, "o job tenta de novo")
	assert.Contains(t, err.Error(), "discover netdisco de SW-TESTE-01")
	assert.Len(t, w.libre, 1, "o librenms foi cadastrado")
	assert.Equal(t, ResultError, w.logs[1].Result)
	assert.Equal(t, 101, w.nbIDs[42].LibreNMS, "o vínculo do que deu certo é gravado")
}
