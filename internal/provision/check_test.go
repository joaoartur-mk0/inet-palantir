package provision

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/notify"
)

type fakeInspector struct{ in Inspection }

func (f fakeInspector) Inspect(context.Context, model.Device, int) (Inspection, error) {
	return f.in, nil
}

type journal struct {
	kinds, msgs []string
	modes       []model.Mode
}

func (j *journal) Journal(_ context.Context, _ int, kind, msg string, mode model.Mode) error {
	j.kinds, j.msgs, j.modes = append(j.kinds, kind), append(j.msgs, msg), append(j.modes, mode)
	return nil
}

type notifier struct {
	sent []string
	err  error
}

func (n *notifier) Send(_ context.Context, m notify.Message, _ model.Mode) error {
	n.sent = append(n.sent, m.Text)
	return n.err
}

func TestPostCheckMensagemComContagens(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)

	j, n := &journal{}, &notifier{}
	pc := &PostCheck{NetBox: w, Monitor: w, Inspector: fakeInspector{Inspection{LibreNMSPorts: 48, NetdiscoKnown: true, NetdiscoPorts: 48, Divergences: 3}},
		Journal: j, Notifier: n, Mode: model.Apply, Log: slog.New(slog.DiscardHandler)}
	require.NoError(t, pc.Run(t.Context(), 42))
	require.Len(t, n.sent, 1)
	msg := n.sent[0]
	assert.Contains(t, msg, "SW-TESTE-01 (192.0.2.10) provisionado")
	assert.Contains(t, msg, "LibreNMS: 48 interfaces (id 101)")
	assert.Contains(t, msg, "Netdisco: 48 interfaces")
	assert.Contains(t, msg, "Divergências entre as fontes: 3")
	assert.Equal(t, []string{"warning"}, j.kinds, "divergência pede atenção")
	assert.Equal(t, []string{msg}, j.msgs, "o mesmo texto vai para o journal")
	assert.Equal(t, []model.Mode{model.Apply}, j.modes)
}

func TestPostCheckTudoCertoEInfo(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	_, err := w.service().Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	j, n := &journal{}, &notifier{err: errors.New("telegram fora")}
	pc := &PostCheck{NetBox: w, Monitor: w, Inspector: fakeInspector{Inspection{LibreNMSPorts: 4, NetdiscoKnown: true, NetdiscoPorts: 4}},
		Journal: j, Notifier: n, Mode: model.Apply, Log: slog.New(slog.DiscardHandler)}
	require.NoError(t, pc.Run(t.Context(), 42), "falha no Telegram não repete o job (o journal já foi escrito)")
	assert.Equal(t, []string{"info"}, j.kinds)
	assert.Contains(t, n.sent[0], "Sem divergências")
}

func TestReportNaoDescoberto(t *testing.T) {
	msg, ok := Report(*deviceOK(), LibreNMSActive, 101, Inspection{DiscoverStatus: "error", Unavailable: []string{"librenms"}})
	assert.False(t, ok)
	assert.Contains(t, msg, "LibreNMS: cadastrado (id 101), sem interfaces ainda")
	assert.Contains(t, msg, "Netdisco: ainda não descobriu (discover: error)")
	assert.Contains(t, msg, "Fontes fora: librenms")
	msg, _ = Report(*deviceOK(), LibreNMSAbsent, 0, Inspection{})
	assert.Contains(t, msg, "LibreNMS: não cadastrado")
	assert.Contains(t, msg, "discover: sem job")
}

func TestPostCheckDeviceExcluido(t *testing.T) {
	w := newWorld(t, model.Apply)
	n := &notifier{}
	pc := &PostCheck{NetBox: w, Monitor: w, Inspector: fakeInspector{}, Journal: &journal{}, Notifier: n, Mode: model.Apply, Log: slog.New(slog.DiscardHandler)}
	require.NoError(t, pc.Run(t.Context(), 99))
	assert.Empty(t, n.sent)
}

func TestPostCheckNaoAnunciaDeviceSaindo(t *testing.T) {
	w := newWorld(t, model.Apply)
	d := deviceOK()
	d.Status = StatusDecommissioning
	w.devices[42] = d
	n := &notifier{}
	pc := &PostCheck{NetBox: w, Monitor: w, Inspector: fakeInspector{}, Journal: &journal{}, Notifier: n, Mode: model.Apply, Log: slog.New(slog.DiscardHandler)}
	require.NoError(t, pc.Run(t.Context(), 42))
	assert.Empty(t, n.sent)
}

type lookupSpy struct {
	*fakeWorld
	ips []netip.Addr
}

func (l *lookupSpy) Lookup(ctx context.Context, id int, ip netip.Addr) (LibreNMSState, int, error) {
	l.ips = append(l.ips, ip)
	return l.fakeWorld.Lookup(ctx, id, ip)
}

func TestPostCheckNaoCaiParaOIPComLibreNMSID(t *testing.T) {
	w := newWorld(t, model.Apply)
	d := deviceOK()
	d.IDs.LibreNMS = 57
	w.devices[42] = d
	spy := &lookupSpy{fakeWorld: w}
	pc := &PostCheck{NetBox: w, Monitor: spy, Inspector: fakeInspector{}, Journal: &journal{}, Notifier: &notifier{}, Mode: model.Apply, Log: slog.New(slog.DiscardHandler)}
	require.NoError(t, pc.Run(t.Context(), 42))
	assert.Equal(t, []netip.Addr{{}}, spy.ips)
}
