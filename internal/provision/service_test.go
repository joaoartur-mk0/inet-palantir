package provision

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/librenms"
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
	// clock é o relógio do serviço e das desativações registradas.
	clock   time.Time
	markers map[int]marker
	// libreAddr sobrepõe o IP que o LibreNMS consulta (hostname não trocado).
	libreAddr map[int]netip.Addr
}

func newWorld(t *testing.T, mode model.Mode) *fakeWorld {
	return &fakeWorld{t: t, mode: mode, devices: map[int]*model.Device{}, libre: map[int]bool{}, libreIP: map[netip.Addr]int{},
		nextID: 100, nd: map[netip.Addr]bool{}, pending: map[string]any{}, ids: map[string]model.ExternalIDs{}, nbIDs: map[int]model.ExternalIDs{},
		clock: time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC), markers: map[int]marker{}, libreAddr: map[int]netip.Addr{}}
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

func (w *fakeWorld) Address(_ context.Context, id int) (netip.Addr, bool, error) {
	if _, ok := w.libre[id]; !ok {
		return netip.Addr{}, false, nil
	}
	if a, ok := w.libreAddr[id]; ok {
		return a, true, nil
	}
	for ip, lid := range w.libreIP {
		if lid == id {
			return ip, true, nil
		}
	}
	return netip.Addr{}, true, nil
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
	if e.Target == TargetNetBox {
		w.markers[e.NetBoxID] = marker{e.Action, w.clock}
	}
	return nil
}

type marker struct {
	kind ActionKind
	at   time.Time
}

func (w *fakeWorld) LastMarker(_ context.Context, id int, _ model.Mode) (ActionKind, time.Time, bool, error) {
	m, ok := w.markers[id]
	return m.kind, m.at, ok, nil
}

func (w *fakeWorld) CountRemovedSinceExit(_ context.Context, id int, _ model.Mode) (int, error) {
	n := 0
	for _, l := range w.logs {
		if l.NetBoxID != id || l.Target != TargetNetBox {
			continue
		}
		switch l.Action {
		case MarkDecommission:
			n = 0
		case MarkRemoved:
			n++
		}
	}
	return n, nil
}

func (w *fakeWorld) FirstDiscover(_ context.Context, id int) (bool, error) {
	n := 0
	for _, l := range w.logs {
		if l.NetBoxID == id && l.Target == Netdisco && l.Action == ActionDiscover && l.Mode == model.Apply && l.Result == ResultOK {
			n++
		}
	}
	return n == 1, nil
}

func (w *fakeWorld) OtherDevicesWithLibreNMSID(_ context.Context, libreID, except int) ([]int, error) {
	var out []int
	for _, ids := range w.ids {
		if ids.LibreNMS == libreID && ids.NetBox != except && ids.NetBox != 0 {
			out = append(out, ids.NetBox)
		}
	}
	return out, nil
}

func (w *fakeWorld) DevicesWithIP(_ context.Context, ip netip.Addr) ([]int, error) {
	var out []int
	for id, d := range w.devices {
		if d.MgmtIP == ip {
			out = append(out, id)
		}
	}
	return out, nil
}

// remove roda a remoção (e a conferência do Netdisco, 30 min depois) e
// exige que a carência já tenha acabado.
func remove(t *testing.T, svc *Service, id int, del *Deleted) {
	t.Helper()
	wait, err := svc.Remove(t.Context(), id, del, time.Time{})
	require.NoError(t, err)
	if wait == VerifyDelay {
		prev, later := svc.Now, svc.now().Add(wait)
		svc.Now = func() time.Time { return later }
		wait, err = svc.Remove(t.Context(), id, del, time.Time{})
		svc.Now = prev
		require.NoError(t, err)
	}
	require.Zero(t, wait)
}

func (w *fakeWorld) OpenPending(_ context.Context, kind, key string, detail any) error {
	w.pending[kind+"|"+key] = detail
	return nil
}

func (w *fakeWorld) ResolvePending(_ context.Context, kind, key string) error {
	delete(w.pending, kind+"|"+key)
	return nil
}

// SaveIDs segue o UpsertIDMap: valores vazios não apagam os já conhecidos.
func (w *fakeWorld) SaveIDs(_ context.Context, name string, ids model.ExternalIDs) error {
	cur := w.ids[name]
	cur.NetBox = cmp.Or(ids.NetBox, cur.NetBox)
	cur.LibreNMS = cmp.Or(ids.LibreNMS, cur.LibreNMS)
	if ids.NetdiscoIP.IsValid() {
		cur.NetdiscoIP = ids.NetdiscoIP
	}
	w.ids[name] = cur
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
func (t topology) RemovePending(context.Context, netip.Addr) (bool, error) { return false, nil }

func (t topology) Remove(_ context.Context, ip netip.Addr, mode model.Mode) error {
	if t.w.write("netdisco.Remove", mode) {
		delete(t.w.nd, ip)
	}
	return nil
}

// fakeCreds dá a mesma credencial SNMP a todo device, menos os de own,
// que têm a sua (nil = sem credencial). rev é a revisão atual de cada
// device (padrão 1) e libre, a registrada no LibreNMS (MarkLibreNMS).
type fakeCreds struct {
	def   *config.SNMPCredential
	own   map[int]*config.SNMPCredential
	rev   map[int]int64
	libre map[int]int64
}

func (f *fakeCreds) SNMP(_ context.Context, netboxID int) (*DeviceSNMP, error) {
	c := f.def
	if o, ok := f.own[netboxID]; ok {
		c = o
	}
	if c == nil {
		return nil, nil
	}
	rev := f.rev[netboxID]
	if rev == 0 {
		rev = 1
	}
	return &DeviceSNMP{Cred: *c, Revision: rev, LibreNMSRevision: f.libre[netboxID]}, nil
}

func (f *fakeCreds) MarkLibreNMS(_ context.Context, netboxID int, revision int64) error {
	if f.libre == nil {
		f.libre = map[int]int64{}
	}
	f.libre[netboxID] = revision
	return nil
}

func (w *fakeWorld) service() *Service {
	return &Service{
		NetBox: w, Monitor: w, Topology: topology{w}, Rec: w, Mode: w.mode,
		Credentials: &fakeCreds{def: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret("comunidade-de-teste")}},
		Log:         slog.New(slog.DiscardHandler),
		Grace:       7 * 24 * time.Hour,
		Now:         func() time.Time { return w.clock },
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
	assert.Equal(t, model.ExternalIDs{LibreNMS: 101}, w.nbIDs[42], "netdisco_ip não é gravado a partir da descoberta")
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
	require.Contains(t, w.pending, PendingBlocked+"|netbox-device:42")

	w.devices[42].Tags = []string{model.TagMonitor}
	_, err = w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingBlocked+"|netbox-device:42", "resolvida quando o device fica completo")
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
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, nil)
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
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, nil)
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
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10")})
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

func TestR8_CarenciaContaDaUltimaDesativacao(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)

	// Dia 0: decommissioning, desativa.
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	// Dia 6: volta a active (reativa); dia 6,9: sai de novo (desativa).
	w.clock = w.clock.Add(6 * 24 * time.Hour)
	w.devices[42].Status = StatusActive
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(21 * time.Hour)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)

	// Dia 7: a remoção agendada na primeira saída espera a nova carência.
	w.clock = w.clock.Add(3 * time.Hour)
	w.calls = nil
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 7*24*time.Hour-3*time.Hour, wait)
	assert.Empty(t, w.calls, "nada removido antes da carência")

	w.clock = w.clock.Add(wait)
	remove(t, svc, 42, nil)
	assert.Equal(t, []string{"librenms.Remove(apply)", "netdisco.Remove(apply)"}, w.calls)
}

func TestExcluidoGuardaOUltimoEstadoNoIDMap(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	// Já monitorado com o vínculo no NetBox, sem id_map do Palantir.
	w.libre[15], w.libreIP[ip], w.nd[ip] = true, 15, true
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: ip, LibreNMSID: 15})
	require.NoError(t, err)
	assert.Equal(t, model.ExternalIDs{NetBox: 42, LibreNMS: 15, NetdiscoIP: ip}, w.ids["SW-TESTE-01"])

	// A remoção agendada antes (sem o último estado) acha pelo id_map.
	w.clock = w.clock.Add(8 * 24 * time.Hour)
	remove(t, svc, 42, nil)
	assert.Contains(t, w.calls, "librenms.Remove(apply)")
	assert.Contains(t, w.calls, "netdisco.Remove(apply)")
}

func TestSNMPv3ViraPendenciaENaoErro(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	svc.Credentials = &fakeCreds{def: &config.SNMPCredential{Version: "v3", Community: config.NewSecret("x")}}
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Ensure(apply)")
	assert.Contains(t, w.calls, "netdisco.EnsureDiscovered(apply)")
	require.Contains(t, w.pending, PendingBlocked+"|netbox-device:42")
}

func TestDescobertaUsaONetdiscoIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	d := deviceOK()
	loop := netip.MustParseAddr("10.0.0.5")
	d.IDs.NetdiscoIP = loop
	w.devices[42] = d
	var asked []netip.Addr
	svc := w.service()
	svc.Topology = recTopology{topology{w}, &asked}
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, []netip.Addr{loop}, asked, "discover vai para o netdisco_ip")
	assert.False(t, w.nbIDs[42].NetdiscoIP.IsValid(), "netdisco_ip não é reescrito com o IP primário")
}

type recTopology struct {
	topology
	asked *[]netip.Addr
}

func (r recTopology) EnsureDiscovered(ctx context.Context, ip netip.Addr, mode model.Mode) error {
	*r.asked = append(*r.asked, ip)
	return r.topology.EnsureDiscovered(ctx, ip, mode)
}

func TestR8_RemocaoComDeviceAindaAtivoDesativaEEspera(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	// A desativação na saída falhou (o LibreNMS segue ativo); a remoção
	// agendada desativa agora e espera a carência inteira.
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	w.calls = nil
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 7*24*time.Hour, wait)
	assert.Equal(t, []string{"librenms.Disable(apply)"}, w.calls, "não remove o que ainda estava ativo")
	assert.Contains(t, w.pending, PendingDisableFailed+"|netbox-device:42", "não fica em silêncio")
	w.clock = w.clock.Add(wait)
	remove(t, svc, 42, nil)
	assert.NotContains(t, w.pending, PendingDisableFailed+"|netbox-device:42", "fecha quando a remoção acontece")
}

func TestR8_CarenciaDeDeviceSoNoNetdisco(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.nd[ip] = true
	d := deviceOK()
	d.Status = StatusDecommissioning
	w.devices[42] = d
	svc := w.service()
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.True(t, out.ScheduleRemoval)
	// Volta e sai de novo pouco antes da remoção agendada.
	w.clock = w.clock.Add(6 * 24 * time.Hour)
	w.devices[42].Status = StatusActive
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(23 * time.Hour)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(time.Hour)
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 7*24*time.Hour-time.Hour, wait, "sem desativação no LibreNMS, a carência conta do marco de saída")
	assert.True(t, w.nd[ip], "nada removido")
}

func TestSNMPv3PendenciaDizOMotivo(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	svc.Credentials = &fakeCreds{def: &config.SNMPCredential{Version: "v3", Community: config.NewSecret("x")}}
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	detail, _ := w.pending[PendingBlocked+"|netbox-device:42"].(map[string]any)
	assert.Contains(t, detail["motivos"], `librenms: com snmp v3, sem suporte no cadastro (só v1 e v2c)`)
}

func TestRemocaoNaoApagaODeviceRecriadoComOMesmoVinculo(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[10] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 10, nil)
	require.NoError(t, err)
	ip := netip.MustParseAddr("192.0.2.10")

	// X é excluído (desativado, remoção agendada) e recriado como X',
	// com o mesmo IP, que reaproveita o device do LibreNMS.
	delete(w.devices, 10)
	_, err = svc.Provision(t.Context(), 10, &Deleted{Name: "SW-TESTE-01", PrimaryIP: ip, LibreNMSID: 101})
	require.NoError(t, err)
	novo := deviceOK()
	novo.IDs.NetBox = 11
	w.devices[11] = novo
	_, err = svc.Provision(t.Context(), 11, nil)
	require.NoError(t, err)
	require.False(t, w.libre[101], "reativado para X'")

	w.clock = w.clock.Add(8 * 24 * time.Hour)
	w.calls = nil
	remove(t, svc, 10, nil)
	assert.Empty(t, w.calls, "nada do X' é removido")
	assert.Contains(t, w.libre, 101)
	assert.True(t, w.nd[ip])
}

func TestExclusaoFechaAPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	d := deviceOK()
	d.Tags = nil
	w.devices[7] = d
	svc := w.service()
	_, err := svc.Provision(t.Context(), 7, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingBlocked+"|netbox-device:7")
	delete(w.devices, 7)
	_, err = svc.Provision(t.Context(), 7, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingBlocked+"|netbox-device:7")
}

func TestR2_RemocaoEmDryRunTerminaSemReagendar(t *testing.T) {
	w := newWorld(t, model.DryRun)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[15], w.libreIP[ip] = false, 15 // ativo no LibreNMS
	d := deviceOK()
	d.Status = StatusDecommissioning
	d.IDs.LibreNMS = 15
	w.devices[42] = d
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, nil)
	var removes []LogEntry
	for _, l := range w.logs {
		if l.Action == ActionRemove {
			removes = append(removes, l)
		}
	}
	require.NotEmpty(t, removes)
	for _, l := range removes {
		assert.Equal(t, ResultSkipped, l.Result)
	}
	assert.False(t, w.libre[15], "nada gravado")
}

func TestRecusaDoCadastroViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	svc.Monitor = refusing{fakeWorld: w}
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err, "recusa não repete o job (não sonda o device de novo)")
	detail, _ := w.pending[PendingBlocked+"|netbox-device:42"].(map[string]any)
	assert.Contains(t, fmt.Sprint(detail["motivos"]), "librenms recusou o cadastro")
	assert.Contains(t, w.calls, "netdisco.EnsureDiscovered(apply)", "o Netdisco segue")

	svc.Monitor = refusing{w, errors.New("librenms: POST /api/v0/devices: HTTP 503")}
	_, err = svc.Provision(t.Context(), 42, nil)
	require.Error(t, err, "falha de transporte repete")
}

type refusing struct {
	*fakeWorld
	err error
}

func (r refusing) Ensure(context.Context, model.Device, config.SNMPCredential, model.Mode) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	return 0, fmt.Errorf("%w: Could not connect to 192.0.2.10, please check the snmp details", librenms.ErrRejected)
}

func TestExcluidoSemLibreNMSIDNaoTocaODonoAtualDoIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[50], w.libreIP[ip], w.nd[ip] = false, 50, true
	// B foi recriado com o IP de A e ainda não foi provisionado (sem id_map).
	b := deviceOK()
	b.IDs.NetBox = 11
	b.Tags = nil
	w.devices[11] = b
	svc := w.service()
	_, err := svc.Provision(t.Context(), 10, &Deleted{Name: "A", PrimaryIP: ip})
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Disable(apply)", "o device do LibreNMS achado pelo IP é do B")
	assert.Zero(t, w.ids["A"].LibreNMS, "nem vai para o id_map do A")

	w.clock = w.clock.Add(8 * 24 * time.Hour)
	w.calls = nil
	remove(t, svc, 10, nil)
	assert.Empty(t, w.calls)
	assert.Contains(t, w.libre, 50)
}

func TestDeviceQuePerdeuOIPAoSairUsaOIDMap(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	ip := netip.MustParseAddr("192.0.2.10")
	// Ao aposentar: decommissioning, sem IP primário e sem librenms_id no
	// NetBox (o PATCH do vínculo tinha falhado).
	d := w.devices[42]
	d.Status, d.MgmtIP, d.IDs.LibreNMS = StatusDecommissioning, netip.Addr{}, 0
	w.calls = nil
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.ScheduleRemoval)
	assert.Equal(t, []string{"librenms.Disable(apply)", "netbox.SetDeviceIDs(apply)"}, w.calls, "desativa e devolve o librenms_id ao NetBox")
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, nil)
	assert.NotContains(t, w.nd, ip, "o Netdisco também, pelo IP do id_map")
}

func TestExcluidoConfereODonoDoIPPrimario(t *testing.T) {
	w := newWorld(t, model.Apply)
	primario, loop := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("10.0.0.9")
	w.libre[60], w.libreIP[primario] = false, 60 // é do device novo
	novo := deviceOK()
	novo.IDs.NetBox = 11
	novo.Tags = nil
	w.devices[11] = novo
	w.ids["A"] = model.ExternalIDs{NetBox: 10, NetdiscoIP: loop}
	svc := w.service()
	_, err := svc.Provision(t.Context(), 10, &Deleted{Name: "A", PrimaryIP: primario})
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Disable(apply)", "achado pelo IP primário, que é do device novo")
}

func TestActiveNaoSeLigaAoDeviceDoLibreNMSDeOutro(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[20], w.libreIP[ip] = true, 20 // de B, desativado
	b := deviceOK()
	b.IDs.NetBox, b.Status = 11, "planned"
	w.devices[11] = b
	w.devices[42] = deviceOK() // A, com o mesmo IP numa migração
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Enable(apply)", "não reativa o device de outro")
	assert.NotContains(t, w.calls, "netbox.SetDeviceIDs(apply)", "nem grava o librenms_id dele")
	detail, _ := w.pending[PendingBlocked+"|netbox-device:42"].(map[string]any)
	assert.Contains(t, fmt.Sprint(detail["motivos"]), "já é de outro device do NetBox")
}

func TestSaindoNaoDesativaODeviceDoLibreNMSDeOutro(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[20], w.libreIP[ip] = false, 20 // de B, ativo
	b := deviceOK()
	b.IDs.NetBox = 11
	w.devices[11] = b
	a := deviceOK()
	a.Status = StatusDecommissioning
	w.devices[42] = a
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Disable(apply)")
	assert.False(t, w.libre[20])
}

func TestExcluidoComIDVelhoNaoPegaODeviceNovoPeloIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[20], w.libreIP[ip] = false, 20 // B; o 10 de A foi apagado à mão
	b := deviceOK()
	b.IDs.NetBox, b.Tags = 11, nil
	w.devices[11] = b
	svc := w.service()
	_, err := svc.Provision(t.Context(), 10, &Deleted{Name: "A", PrimaryIP: ip, LibreNMSID: 10})
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Disable(apply)")
	w.clock = w.clock.Add(8 * 24 * time.Hour)
	w.calls = nil
	remove(t, svc, 10, nil)
	assert.NotContains(t, w.calls, "librenms.Remove(apply)")
	assert.Contains(t, w.libre, 20)
}

func TestSemIPPrimarioAchaOLibreNMSPeloIPDoIDMap(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[33], w.libreIP[ip], w.nd[ip] = false, 33, true // importado sem librenms_id
	d := deviceOK()
	d.Status, d.MgmtIP = StatusDecommissioning, netip.Addr{}
	w.devices[42] = d
	w.ids["SW-TESTE-01"] = model.ExternalIDs{NetBox: 42, NetdiscoIP: ip}
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.calls, "librenms.Disable(apply)")
}

func TestDiscoverRepetidoNaoAnunciaDeNovo(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	svc.Topology = forgetful{topology{w}}
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.Provisioned, "primeiro cadastro")
	// O Netdisco ainda não descobriu; uma edição no NetBox pede de novo.
	out, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.False(t, out.Provisioned, "sem novo post_provision_check")
}

// forgetful é um Netdisco que aceita o discover mas não descobre.
type forgetful struct{ topology }

func (f forgetful) EnsureDiscovered(_ context.Context, _ netip.Addr, mode model.Mode) error {
	f.w.write("netdisco.EnsureDiscovered", mode)
	return nil
}

type unnamed struct{ *fakeWorld }

func (unnamed) Device(context.Context, int) (*model.Device, error) {
	return nil, fmt.Errorf("netbox: device 5: %w", model.ErrUnnamedDevice)
}

func TestDeviceSemNomeNaoEProvisionado(t *testing.T) {
	w := newWorld(t, model.Apply)
	svc := w.service()
	svc.NetBox = unnamed{w}
	out, err := svc.Provision(t.Context(), 5, nil)
	require.NoError(t, err, "sem erro repetido no job")
	assert.Equal(t, Outcome{}, out)
	wait, err := svc.Remove(t.Context(), 5, nil, time.Time{})
	require.NoError(t, err)
	assert.Zero(t, wait)
	assert.Empty(t, w.calls)
}

func TestExcluidoUsaONetdiscoIPDoWebhook(t *testing.T) {
	w := newWorld(t, model.Apply)
	primario, nd := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("10.0.0.9")
	w.nd[nd] = true
	svc := w.service()
	out, err := svc.Provision(t.Context(), 10, &Deleted{Name: "A", PrimaryIP: primario, NetdiscoIP: nd})
	require.NoError(t, err)
	assert.True(t, out.ScheduleRemoval)
	w.clock = w.clock.Add(8 * 24 * time.Hour)
	remove(t, svc, 10, nil)
	assert.Contains(t, w.calls, "netdisco.Remove(apply)")
	assert.False(t, w.nd[nd])
}

func TestLibreNMSIDVelhoNaoAdotaOutroPeloIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[30], w.libreIP[ip] = false, 30 // de outro device, sem o IP numa interface
	d := deviceOK()
	d.IDs.LibreNMS = 7 // apagado do LibreNMS
	w.devices[42] = d
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.calls, "librenms.Ensure(apply)", "cadastra de novo; um duplicado é recusado pelo LibreNMS e vira pendência")
	assert.NotEqual(t, 30, w.nbIDs[42].LibreNMS, "não adota o 30")
}

func TestTrocaDeIPPrimarioViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	velho := netip.MustParseAddr("192.0.2.10")
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.11")
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	detail, ok := w.pending[PendingIPChanged+"|netbox-device:42"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "192.0.2.10", detail["netdisco_ip_antigo"])
	assert.Equal(t, velho, w.ids["SW-TESTE-01"].NetdiscoIP, "o IP antigo fica no id_map")

	w.devices[42].MgmtIP = velho
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42", "fecha quando volta")
}

type failingDisable struct{ *fakeWorld }

func (failingDisable) Disable(context.Context, int, model.Mode) error {
	return errors.New("librenms: PATCH: HTTP 500")
}

func TestR8_DesativacaoQueFalhaNaRemocaoEsperaENaoSePerde(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	svc.Monitor = failingDisable{w}
	_, _ = svc.Provision(t.Context(), 42, nil) // a desativação na saída falha
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err, "não esgota as tentativas do job")
	assert.Equal(t, RemoveRetry, wait, "tenta desativar de novo em 1 h, sem esperar a carência com o device monitorado")
	assert.Contains(t, w.pending, PendingDisableFailed+"|netbox-device:42")
}

func TestTrocaDeIPFechaQuandoONetdiscoTemSoONovo(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	velho, novo := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	w.devices[42].MgmtIP = novo
	_, err = svc.Provision(t.Context(), 42, nil) // discover do novo; o velho segue no Netdisco
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	delete(w.nd, velho) // o operador removeu o antigo do Netdisco...
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42", "o LibreNMS ainda consulta o IP antigo")
	w.libreAddr[101] = novo // ...e trocou o hostname no LibreNMS
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	assert.Equal(t, novo, w.ids["SW-TESTE-01"].NetdiscoIP, "o id_map passa ao IP novo")
}

type failingRemove struct{ *fakeWorld }

func (failingRemove) Remove(context.Context, int, model.Mode) error {
	return errors.New("librenms: DELETE: HTTP 503")
}

func TestR8_RemocaoQueFalhaViraPendenciaENaoSePerde(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	svc.Monitor = failingRemove{w}
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err, "o job não esgota as tentativas")
	assert.Equal(t, time.Hour, wait)
	assert.Contains(t, w.pending, PendingRemoveFailed+"|netbox-device:42")

	// Voltou a active: as pendências da saída fecham.
	svc.Monitor = w
	w.devices[42].Status = StatusActive
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingRemoveFailed+"|netbox-device:42")
}

func TestRemocaoSemVinculoViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	wait, err := w.service().Remove(t.Context(), 99, nil, time.Time{})
	require.NoError(t, err)
	assert.Zero(t, wait)
	assert.Contains(t, w.pending, PendingRemoveFailed+"|netbox-device:99", "não some em silêncio")
}

func TestExclusaoFechaAPendenciaDeTrocaDeIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.11")
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	delete(w.devices, 42)
	ultimo := &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.11")}
	_, err = svc.Provision(t.Context(), 42, ultimo)
	require.NoError(t, err)
	assert.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42", "segue aberta até a remoção tirar os dois IPs")
	w.nd[netip.MustParseAddr("192.0.2.11")] = true
	w.clock = w.clock.Add(8 * 24 * time.Hour)
	w.calls = nil
	remove(t, svc, 42, ultimo)
	assert.Empty(t, w.nd, "o IP antigo e o novo saem do Netdisco")
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42")
}

// stickyND aceita o delete mas o device continua no Netdisco.
type stickyND struct{ topology }

func (s stickyND) Remove(_ context.Context, _ netip.Addr, mode model.Mode) error {
	s.w.write("netdisco.Remove", mode)
	return nil
}

func TestR9_DeleteDoNetdiscoQueNaoPegaViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	svc.Topology = stickyND{topology{w}}
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, VerifyDelay, wait, "confere depois")
	assert.NotContains(t, w.pending, PendingRemoveFailed+"|netbox-device:42")

	w.clock = w.clock.Add(wait)
	_, err = svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Contains(t, w.pending, PendingRemoveFailed+"|netbox-device:42", "o device segue no Netdisco: não fica em silêncio")
}

func TestR8_SemMarcoACarenciaContaDoAgendamento(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.nd[ip] = true
	w.ids["A"] = model.ExternalIDs{NetBox: 10, NetdiscoIP: ip}
	svc := w.service()
	agendada := w.clock
	w.clock = w.clock.Add(7 * 24 * time.Hour) // a exclusão falhou antes do marco
	w.calls = nil
	wait, err := svc.Remove(t.Context(), 10, nil, agendada)
	require.NoError(t, err)
	assert.Equal(t, VerifyDelay, wait, "a carência do agendamento já passou: remove, sem esperar outra")
	assert.Contains(t, w.calls, "netdisco.Remove(apply)")
}

func TestR8_DepoisDeRemovidoAProximaSaidaContaACarencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, nil) // removido e conferido

	// Volta, é provisionado de novo e sai outra vez.
	w.devices[42].Status = StatusActive
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(time.Hour)
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 7*24*time.Hour-time.Hour, wait, "a nova saída tem a carência inteira")
	assert.NotContains(t, w.pending, PendingRemoveFailed+"|netbox-device:42")
}

func TestRemocaoCanceladaNaoFechaATrocaDeIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.11")
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	_, err = svc.Remove(t.Context(), 42, nil, time.Time{}) // device active: cancelada
	require.NoError(t, err)
	assert.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
}

func TestDeviceSemNomeNoIDMapContaComoDono(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[12], w.libreIP[ip] = false, 12
	w.ids["painel"] = model.ExternalIDs{NetBox: 77, LibreNMS: 12}
	svc := w.service()
	svc.NetBox = unnamedOnly{w, 77}
	_, err := svc.Provision(t.Context(), 10, &Deleted{Name: "A", LibreNMSID: 12})
	require.NoError(t, err, "o device sem nome não trava o outro")
	assert.NotContains(t, w.calls, "librenms.Disable(apply)", "o 12 é do device sem nome")
}

// unnamedOnly devolve ErrUnnamedDevice só para o id dado.
type unnamedOnly struct {
	*fakeWorld
	id int
}

func (u unnamedOnly) Device(ctx context.Context, id int) (*model.Device, error) {
	if id == u.id {
		return nil, fmt.Errorf("netbox: device %d: %w", id, model.ErrUnnamedDevice)
	}
	return u.fakeWorld.Device(ctx, id)
}

func TestFrotaImportadaGanhaOIPDoNetdiscoNoIDMap(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[15], w.libreIP[ip], w.nd[ip] = false, 15, true
	d := deviceOK()
	d.IDs.LibreNMS = 15
	w.devices[42] = d
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, ip, w.ids["SW-TESTE-01"].NetdiscoIP)
}

func TestTrocaDoNetdiscoIPViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	d := deviceOK()
	d.IDs.NetdiscoIP = netip.MustParseAddr("10.0.0.1")
	w.devices[42] = d
	w.nd[d.IDs.NetdiscoIP] = true
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].IDs.NetdiscoIP = netip.MustParseAddr("10.0.0.9")
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
}

func TestR2_DryRunNaoFechaPendenciasReais(t *testing.T) {
	w := newWorld(t, model.DryRun)
	ip := netip.MustParseAddr("192.0.2.10")
	w.nd[ip] = true
	d := deviceOK()
	d.Status = StatusDecommissioning
	w.devices[42] = d
	w.pending[PendingIPChanged+"|netbox-device:42"] = "aberta"
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.clock = w.clock.Add(8 * 24 * time.Hour)
	remove(t, svc, 42, nil)
	assert.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42", "nada saiu de fato")
}

// queuedND: o delete foi aceito e ainda espera na fila do Netdisco.
type queuedND struct{ stickyND }

func (queuedND) RemovePending(context.Context, netip.Addr) (bool, error) { return true, nil }

func TestDeleteAindaNaFilaNaoViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	svc.Topology = queuedND{stickyND{topology{w}}}
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	_, err = svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	w.clock = w.clock.Add(VerifyDelay)
	wait, err := svc.Remove(t.Context(), 42, nil, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, VerifyDelay, wait, "espera a fila do Netdisco")
	assert.NotContains(t, w.pending, PendingRemoveFailed+"|netbox-device:42")
}

func TestTrocaNaoConcluidaESaidaRemovemOsDoisIPs(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	velho, novo := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	w.devices[42].MgmtIP = novo
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, velho, w.ids["SW-TESTE-01"].NetdiscoIP, "o IP antigo segue no id_map com o device saindo")
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	remove(t, svc, 42, nil)
	assert.Empty(t, w.nd, "os dois IPs saem do Netdisco")
}

func TestExcluidoForaDasFerramentasFechaAsPendencias(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.ids["A"] = model.ExternalIDs{NetBox: 10, NetdiscoIP: netip.MustParseAddr("192.0.2.10")}
	w.pending[PendingIPChanged+"|netbox-device:10"] = "aberta"
	out, err := w.service().Provision(t.Context(), 10, &Deleted{Name: "A"})
	require.NoError(t, err)
	assert.False(t, out.ScheduleRemoval)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:10")
}

func TestTrocaDeIPComLibreNMSSoNoIDMapNaoFechaSozinha(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].IDs.LibreNMS = 0 // o custom field foi limpo; o id_map guarda o 101
	velho, novo := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	w.devices[42].MgmtIP = novo
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	delete(w.nd, velho)
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42", "o LibreNMS (achado pelo id_map) ainda está no IP antigo")
}

func TestFrotaImportadaComNetdiscoIPAvisaATrocaDoPrimario(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[15], w.libreIP[ip], w.nd[ip] = false, 15, true
	d := deviceOK()
	d.IDs.LibreNMS, d.IDs.NetdiscoIP = 15, ip // como a importação grava
	w.devices[42] = d
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.99") // o netdisco_ip não muda
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	detail, ok := w.pending[PendingIPChanged+"|netbox-device:42"].(map[string]any)
	require.True(t, ok, "o LibreNMS segue no IP antigo")
	assert.Equal(t, "192.0.2.10", detail["librenms_ip"])
}

func TestSaindoComLibreNMSIDVelhoEDeviceNoIPViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[90], w.libreIP[ip] = false, 90 // recadastrado à mão com outro id
	_, err := w.service().Provision(t.Context(), 10, &Deleted{Name: "A", PrimaryIP: ip, LibreNMSID: 57})
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Disable(apply)", "não desativa sozinho")
	detail, ok := w.pending[PendingLibreNMSOrphan+"|netbox-device:10"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 90, detail["librenms_id_com_o_ip"])
}

func TestFalhaPermanenteViraPendenciaEFechaNoSucesso(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	require.NoError(t, svc.Failed(t.Context(), 42, errors.New("netbox: PATCH: HTTP 403")))
	require.Contains(t, w.pending, PendingFailed+"|netbox-device:42")
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingFailed+"|netbox-device:42")
}

func TestDeviceQueVoltaAoNetdiscoParaDePedirRemocao(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = StatusDecommissioning
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	svc.Topology = stickyND{topology{w}} // redescoberto pelos vizinhos
	w.clock = w.clock.Add(7 * 24 * time.Hour)
	var wait time.Duration
	for range maxRedeletes + 1 {
		wait, err = svc.Remove(t.Context(), 42, nil, time.Time{})
		require.NoError(t, err)
		w.clock = w.clock.Add(VerifyDelay)
	}
	assert.Equal(t, RemoveRetry, wait, "para de pedir o delete, mas segue conferindo de hora em hora")
	n := 0
	for _, c := range w.calls {
		if c == "netdisco.Remove(apply)" {
			n++
		}
	}
	assert.Equal(t, maxRedeletes, n, "nenhum delete além do limite")
	detail, _ := w.pending[PendingRemoveFailed+"|netbox-device:42"].(map[string]any)
	assert.Contains(t, fmt.Sprint(detail["motivo"]), "volta ao Netdisco")
}

func TestPendenciaOrfaFechaQuandoOConflitoSome(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[90], w.libreIP[ip] = false, 90
	svc := w.service()
	del := &Deleted{Name: "A", PrimaryIP: ip, LibreNMSID: 57}
	_, err := svc.Provision(t.Context(), 10, del)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingLibreNMSOrphan+"|netbox-device:10")
	delete(w.libre, 90)
	delete(w.libreIP, ip)
	_, err = svc.Provision(t.Context(), 10, del)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingLibreNMSOrphan+"|netbox-device:10")
}

func TestTrocaDeIPSemONetdiscoConhecerOAntigoNaoViraPendencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	svc.Topology = forgetful{topology{w}} // o Netdisco nunca descobriu o device
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	novo := netip.MustParseAddr("192.0.2.11")
	w.devices[42].MgmtIP = novo
	w.libreAddr[101] = novo // o LibreNMS já está no IP novo
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42", "nada a remover do Netdisco")
	assert.Equal(t, novo, w.ids["SW-TESTE-01"].NetdiscoIP)
	assert.True(t, out.Provisioned, "a descoberta do IP novo é conferida")
}

func TestR8_JobAntigoContaACarenciaDaVolta(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.nd[ip] = true
	w.ids["A"] = model.ExternalIDs{NetBox: 10, NetdiscoIP: ip}
	svc := w.service()
	agendado := w.clock // job da primeira saída
	w.clock = w.clock.Add(24 * time.Hour)
	require.NoError(t, svc.mark(t.Context(), 10, "A", MarkRestore)) // voltou no dia 1
	w.clock = w.clock.Add(6 * 24 * time.Hour)                       // dia 7: excluído, sem marco novo
	wait, err := svc.Remove(t.Context(), 10, nil, agendado)
	require.NoError(t, err)
	assert.Equal(t, 24*time.Hour, wait, "conta da volta, não do job antigo")
}

func TestR2_PendenciaDeFalhaFechaEmDryRun(t *testing.T) {
	w := newWorld(t, model.DryRun)
	w.devices[42] = deviceOK()
	svc := w.service()
	require.NoError(t, svc.Failed(t.Context(), 42, errors.New("librenms fora")))
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingFailed+"|netbox-device:42")
}

func TestOrfaDeExcluidoForaDasFerramentasAgendaAConferencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	ip := netip.MustParseAddr("192.0.2.10")
	w.libre[90], w.libreIP[ip] = false, 90 // recadastrado à mão com outro id
	svc := w.service()
	del := &Deleted{Name: "A", PrimaryIP: ip, LibreNMSID: 57}
	out, err := svc.Provision(t.Context(), 10, del)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingLibreNMSOrphan+"|netbox-device:10")
	assert.True(t, out.ScheduleRemoval, "sem outro evento do excluído, só a remoção agendada fecha a pendência")

	w.clock = w.clock.Add(7 * 24 * time.Hour)
	wait, err := svc.Remove(t.Context(), 10, del, time.Time{})
	require.NoError(t, err)
	assert.Zero(t, wait)
	assert.NotContains(t, w.pending, PendingLibreNMSOrphan+"|netbox-device:10", "fecha quando a remoção termina")
	assert.NotContains(t, w.calls, "librenms.Remove(apply)", "o device do LibreNMS com o IP não é tocado")
}

func TestTrocaDeIPComHostnameDNSNaoFechaSemConferirOLibreNMS(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	velho, novo := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	w.libreAddr[101] = netip.Addr{} // hostname DNS, sem o campo ip
	delete(w.nd, velho)             // o Netdisco não tem mais o IP antigo
	w.devices[42].MgmtIP = novo
	for range 2 {
		_, err = svc.Provision(t.Context(), 42, nil)
		require.NoError(t, err)
		require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42", "o LibreNMS não foi conferido no IP novo")
		assert.Equal(t, velho, w.ids["SW-TESTE-01"].NetdiscoIP, "o id_map só passa ao IP novo com a troca concluída")
	}
	w.libreAddr[101] = novo
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	assert.Equal(t, novo, w.ids["SW-TESTE-01"].NetdiscoIP)
}

func TestTrocaDeIPPendentePedeNovaConferencia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.False(t, out.Recheck)
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.11")
	out, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	assert.True(t, out.Recheck, "a correção é feita nas ferramentas, sem evento do NetBox")

	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.10")
	out, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.False(t, out.Recheck, "sem pendência, sem nova conferência")
}

func TestR2_TrocaDeIPEmDryRunNaoPedeNovaConferencia(t *testing.T) {
	w := newWorld(t, model.DryRun)
	w.devices[42] = deviceOK()
	ip := netip.MustParseAddr("192.0.2.10")
	w.nd[ip], w.libre[15], w.libreIP[ip] = true, false, 15
	w.devices[42].IDs.LibreNMS = 15
	w.ids["SW-TESTE-01"] = model.ExternalIDs{NetBox: 42, LibreNMS: 15, NetdiscoIP: ip}
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.11")
	out, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.False(t, out.Recheck, "em dry-run a pendência não fecha: conferir de novo seria um laço")
}

func TestDeviceSemNomeFechaAsPendenciasDoProvisionamento(t *testing.T) {
	w := newWorld(t, model.Apply)
	svc := w.service()
	require.NoError(t, svc.Failed(t.Context(), 7, errors.New("librenms fora")))
	require.NoError(t, svc.Rec.OpenPending(t.Context(), PendingBlocked, pendingKey(7), map[string]any{}))
	svc.NetBox = unnamedOnly{w, 7}
	_, err := svc.Provision(t.Context(), 7, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingFailed+"|netbox-device:7", "o job termina e nada mais a fecharia")
	assert.NotContains(t, w.pending, PendingBlocked+"|netbox-device:7")
}

func TestConferenciaDaTrocaDeIPSoLeAsFerramentas(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	velho, novo := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	w.devices[42].MgmtIP = novo
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	delete(w.nd, novo) // o IP novo ainda não respondeu ao discover
	w.calls = nil
	pending, err := svc.RecheckIP(t.Context(), 42)
	require.NoError(t, err)
	assert.True(t, pending)
	assert.Empty(t, w.calls, "nem discover, nem add_device, nem PATCH")

	delete(w.nd, velho) // o operador removeu o antigo do Netdisco
	w.libreAddr[101] = novo
	pending, err = svc.RecheckIP(t.Context(), 42)
	require.NoError(t, err)
	assert.False(t, pending)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	assert.Equal(t, novo, w.ids["SW-TESTE-01"].NetdiscoIP)
}

func TestConferenciaDaTrocaDeIPTerminaComDeviceSaindoOuExcluido(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = with(func(d *model.Device) { d.Status = StatusDecommissioning })
	svc := w.service()
	pending, err := svc.RecheckIP(t.Context(), 42)
	require.NoError(t, err)
	assert.False(t, pending, "a remoção cuida do device saindo")
	pending, err = svc.RecheckIP(t.Context(), 99)
	require.NoError(t, err)
	assert.False(t, pending, "excluído: sem remoção duplicada nem nova conferência")
	assert.Empty(t, w.calls)
}

func TestTrocaDeIPDeDeviceOfflineSegueConferidaEFecha(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	velho, novo := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	w.devices[42].MgmtIP = novo
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].Status = "offline"
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.Recheck, "offline segue nas ferramentas: a troca continua conferida")
	delete(w.nd, velho)
	w.libreAddr[101] = novo
	pending, err := svc.RecheckIP(t.Context(), 42)
	require.NoError(t, err)
	assert.False(t, pending)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:42")
}

func TestDeviceSemNomeFechaATrocaDeIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	svc := w.service()
	require.NoError(t, svc.Rec.OpenPending(t.Context(), PendingIPChanged, pendingKey(7), map[string]any{}))
	svc.NetBox = unnamedOnly{w, 7}
	_, err := svc.Provision(t.Context(), 7, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingIPChanged+"|netbox-device:7", "a conferência termina com o device sem nome")
}

func TestTrocaDeIPNaoFechaQuandoODevicePerdeOIP(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	w.devices[42].MgmtIP = netip.MustParseAddr("192.0.2.11")
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42")
	w.devices[42].Status, w.devices[42].MgmtIP = "offline", netip.Addr{}
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.pending, PendingIPChanged+"|netbox-device:42", "o IP antigo segue no Netdisco")
}

func TestR7_SemCredencialDoDeviceBloqueia(t *testing.T) {
	for name, own := range map[string]*config.SNMPCredential{
		"sem credencial":   nil,
		"comunidade vazia": {Version: "v2c"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, model.Apply)
			w.devices[42] = deviceOK()
			svc := w.service()
			svc.Credentials = &fakeCreds{def: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret("de-outro")}, own: map[int]*config.SNMPCredential{42: own}}
			_, err := svc.Provision(t.Context(), 42, nil)
			require.NoError(t, err)
			assert.NotContains(t, w.calls, "librenms.Ensure(apply)", "sem a credencial do próprio device não cadastra no LibreNMS")
			assert.Contains(t, w.calls, "netdisco.EnsureDiscovered(apply)", "o Netdisco usa o snmp_auth dele")
		})
	}
}

func TestCredencialSNMPNovaRecadastraNoLibreNMS(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	creds := svc.Credentials.(*fakeCreds)

	// Primeiro cadastro: registra a revisão com que o device entrou.
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), creds.libre[42])
	oldID := w.devices[42].IDs.LibreNMS
	require.NotZero(t, oldID)

	// Mesma revisão: nada muda no LibreNMS.
	w.calls = nil
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Remove(apply)")
	assert.NotContains(t, w.calls, "librenms.Ensure(apply)")

	// Credencial trocada no Palantir: sai e volta com a nova.
	creds.rev = map[int]int64{42: 2}
	w.calls = nil
	out, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"librenms.Remove(apply)", "librenms.Ensure(apply)"}, w.calls[:2])
	assert.True(t, out.Provisioned, "o recadastro é conferido como um cadastro novo")
	assert.Equal(t, int64(2), creds.libre[42])
	assert.NotEqual(t, oldID, w.devices[42].IDs.LibreNMS, "o vínculo vai para o id novo")
}

func TestDeviceJaNoLibreNMSNaoRecadastraNaPrimeiraVez(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	creds := svc.Credentials.(*fakeCreds)

	// Sem revisão registrada (device de antes da 0010) e credencial já na
	// revisão 3: vira a referência, sem remover nada.
	creds.libre = nil
	creds.rev = map[int]int64{42: 3}
	w.calls = nil
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.calls, "librenms.Remove(apply)")
	assert.Equal(t, int64(3), creds.libre[42])
}

func TestR2_RecadastroEmDryRunNaoGrava(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)

	w.mode = model.DryRun
	svc := w.service()
	svc.Credentials = &fakeCreds{def: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret("nova")},
		rev: map[int]int64{42: 2}, libre: map[int]int64{42: 1}}
	before := w.devices[42].IDs.LibreNMS
	w.calls = nil
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.calls, "librenms.Remove(dry-run)")
	assert.Equal(t, before, w.devices[42].IDs.LibreNMS)
	assert.Equal(t, int64(1), svc.Credentials.(*fakeCreds).libre[42], "em dry-run a revisão não é registrada")
}

// fakeRegistry diz quais devices do NetBox (ou IPs) continuam no cadastro.
type fakeRegistry struct {
	ids      map[int]bool
	ips      map[netip.Addr]bool
	deleting map[int]bool
}

func (f fakeRegistry) Deleting(_ context.Context, id int) (bool, error) { return f.deleting[id], nil }

func (f fakeRegistry) Registered(_ context.Context, id int, ip netip.Addr) (bool, error) {
	return f.ids[id] || f.ips[ip], nil
}

func TestR8_ApagadoForaDoPortalVolta(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	libre, nd := len(w.libre), len(w.nd)

	// Excluído direto no NetBox; o device continua no cadastro do Palantir.
	delete(w.devices, 42)
	svc.Registry = fakeRegistry{ids: map[int]bool{42: true}}
	w.calls = nil
	out, err := svc.Provision(t.Context(), 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10")})
	require.NoError(t, err)
	assert.False(t, out.ScheduleRemoval, "sem carência: o ciclo recria o device")
	assert.Empty(t, w.calls, "nem desativa nem remove das ferramentas")

	// Uma remoção agendada antes (ou por outro caminho) também não remove.
	w.clock = w.clock.Add(30 * 24 * time.Hour)
	remove(t, svc, 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10")})
	assert.Empty(t, w.calls)
	assert.Len(t, w.libre, libre)
	assert.Len(t, w.nd, nd)

	// Fora do cadastro (excluído pelo portal), a exclusão segue como antes.
	svc.Registry = fakeRegistry{}
	out, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.True(t, out.ScheduleRemoval)
}

func TestR4_ExclusaoPeloPortalTiraDasFerramentasNaHora(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc := w.service()
	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.NotEmpty(t, w.libre)
	require.NotEmpty(t, w.nd)

	// Excluído pelo portal, ainda no NetBox: não volta a ser provisionado.
	svc.Registry = fakeRegistry{deleting: map[int]bool{42: true}}
	w.calls = nil
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Empty(t, w.calls, "a cascata o tira; o provisionamento não mexe")

	// A cascata tira na hora, sem carência (R8).
	require.NoError(t, svc.Purge(t.Context(), 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10")}))
	assert.Empty(t, w.libre, "fora do LibreNMS")
	for ip, known := range w.nd {
		assert.False(t, known, "fora do Netdisco: %s", ip)
	}
	// De novo: nada a tirar, nada quebra (R3).
	w.calls = nil
	require.NoError(t, svc.Purge(t.Context(), 42, &Deleted{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10")}))
}

func TestR2_ExclusaoPeloPortalEmDryRunNaoGrava(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	libre, nd := len(w.libre), len(w.nd)

	w.mode = model.DryRun
	svc := w.service()
	require.NoError(t, svc.Purge(t.Context(), 42, nil))
	assert.Len(t, w.libre, libre, "dry-run não remove (R2)")
	assert.Len(t, w.nd, nd)
}

// authGate é o device_auth do Netdisco nos testes.
type authGate struct{ ready bool }

func (g *authGate) DeviceAuthReady(context.Context, int) (bool, error) { return g.ready, nil }

func TestDiscoverEsperaODeviceAuth(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	svc, inv := inventoried(w)
	gate := &authGate{}
	svc.DeviceAuth = gate

	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	for _, c := range w.calls {
		assert.NotContains(t, c, "netdisco.EnsureDiscovered", "sem a community no device_auth, o discover falharia")
	}
	assert.Contains(t, w.calls, "librenms.Ensure(apply)", "o LibreNMS não espera o Netdisco")
	row := inv.rows[42]
	assert.Equal(t, StateWaiting, row.State)
	assert.Contains(t, row.Reasons, waitingDeviceAuth)
	assert.True(t, row.Retry, "o provision_retry volta ao device")

	gate.ready = true
	w.calls = nil
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.Contains(t, w.calls, "netdisco.EnsureDiscovered(apply)")
	assert.NotContains(t, inv.rows[42].Reasons, waitingDeviceAuth)
}
