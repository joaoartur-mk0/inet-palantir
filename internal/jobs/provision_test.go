package jobs

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

type fakeProvisioner struct {
	mu        sync.Mutex
	provision []int
	deleted   []*provision.Deleted
	removed   []int
	out       provision.Outcome
	err       error // devolvido por Provision e Remove
	failed    int
	// recheck é o resultado de RecheckIP; rechecks conta as chamadas.
	recheck  bool
	rechecks int
}

func (f *fakeProvisioner) RecheckIP(context.Context, int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rechecks++
	return f.recheck, nil
}

func (f *fakeProvisioner) Provision(_ context.Context, id int, del *provision.Deleted) (provision.Outcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.provision = append(f.provision, id)
	f.deleted = append(f.deleted, del)
	return f.out, f.err
}

func (f *fakeProvisioner) Remove(_ context.Context, id int, _ *provision.Deleted, _ time.Time) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return 0, f.err
}

func (f *fakeProvisioner) Failed(context.Context, int, error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed++
	return nil
}

func (f *fakeProvisioner) calls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.provision...)
}

func clienteComProvisionamento(t *testing.T, prov *Provisioning) (context.Context, *Client) {
	t.Helper()
	ctx, pool, _ := novoCliente(t)
	c, err := NewClient(pool, config.Defaults().Concurrency, slog.New(slog.DiscardHandler), prov, nil, nil)
	require.NoError(t, err)
	return ctx, c
}

func evento(ctx context.Context, t *testing.T, c *Client, rid, model string, id int, del *provision.Deleted) {
	t.Helper()
	_, err := c.RecordWebhook(ctx, store.InsertWebhookEventParams{RequestID: rid, Model: model, Event: "updated", ObjectID: int32(id), Username: "noc"}, //nolint:gosec // ids pequenos de teste
		&NetboxEventArgs{RequestID: rid, Model: model, Event: "updated", ObjectID: id, Deleted: del})
	require.NoError(t, err)
}

func TestNetboxEventProvisionaDevice(t *testing.T) {
	fp := &fakeProvisioner{out: provision.Outcome{ScheduleRemoval: true}}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: 7 * 24 * time.Hour})
	require.True(t, c.Working())
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "r1", "dcim.interface", 9, nil)
	evento(ctx, t, c, "r2", "dcim.device", 42, nil)
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, []int{42}, fp.calls(), "só device provisiona")

	// Remoção agendada para depois da carência (R8), uma por device.
	var n int
	var at time.Time
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT count(*), coalesce(max(scheduled_at), now()) FROM river_job WHERE kind = 'remove_device' AND state = 'scheduled'`).Scan(&n, &at) == nil && n == 1
	}, 10*time.Second, 100*time.Millisecond)
	assert.WithinDuration(t, time.Now().Add(7*24*time.Hour), at, time.Minute)
	assert.Empty(t, fp.removed, "nada removido antes da carência")
}

func TestNetboxEventJuntaEventosDoMesmoDevice(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour, Debounce: time.Hour})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "a", "dcim.device", 42, nil)
	evento(ctx, t, c, "b", "dcim.device", 42, nil)
	evento(ctx, t, c, "c", "dcim.device", 43, nil)
	contar := func() int {
		var n int
		_ = c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'netbox_event' AND state = 'completed'`).Scan(&n)
		return n
	}
	require.Eventually(t, func() bool { return contar() == 3 }, 20*time.Second, 100*time.Millisecond)
	var n int
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'provision_device'`).Scan(&n))
	assert.Equal(t, 2, n, "um provision_device agendado por device")
}

func TestNetboxEventDeExclusaoLevaOUltimoEstado(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "x", "dcim.device", 42, &provision.Deleted{Name: "SW-TESTE-01", LibreNMSID: 15})
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	fp.mu.Lock()
	defer fp.mu.Unlock()
	require.NotNil(t, fp.deleted[0])
	assert.Equal(t, 15, fp.deleted[0].LibreNMSID)
}

func TestStartDepoisDeStopNaoInicia(t *testing.T) {
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: &fakeProvisioner{}, RemovalGrace: time.Hour})
	require.NoError(t, c.Stop(ctx))
	require.ErrorIs(t, c.Start(ctx), errStopped)
	c.StartRetrying(ctx, time.Millisecond) // volta na hora, sem laço
}

type fakePostCheck struct {
	mu  sync.Mutex
	ids []int
}

func (f *fakePostCheck) Run(_ context.Context, id int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
	return nil
}

func (f *fakePostCheck) calls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.ids...)
}

func TestPostProvisionCheckDepoisDoCadastro(t *testing.T) {
	fp := &fakeProvisioner{out: provision.Outcome{Provisioned: true}}
	pc := &fakePostCheck{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour, PostCheck: pc})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "p1", "dcim.device", 42, nil)
	require.Eventually(t, func() bool { return len(pc.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, []int{42}, pc.calls())
}

func TestStopDesisteNoPrazoComInicioPreso(t *testing.T) {
	_, c := clienteComProvisionamento(t, &Provisioning{Service: &fakeProvisioner{}, RemovalGrace: time.Hour})
	c.lock <- struct{}{} // um Start preso esperando o banco
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, c.Stop(ctx), context.DeadlineExceeded)
	<-c.lock
}

func TestEventoDuranteJobEmExecucaoGanhaAcompanhamento(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour, Debounce: time.Hour})
	// Um provision_device do device 42 "rodando" (leu o NetBox antes da mudança).
	res, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 42}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
	require.NoError(t, err)
	_, err = c.pool.Exec(ctx, `UPDATE river_job SET state = 'running', attempted_at = now(), attempt = 1 WHERE id = $1`, res.Job.ID)
	require.NoError(t, err)
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "durante", "dcim.device", 42, nil)
	var after int64
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT coalesce(max((args->>'after')::bigint), 0) FROM river_job WHERE kind = 'provision_device'`).Scan(&after) == nil && after != 0
	}, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, res.Job.ID, after, "acompanhamento do job em execução")
}

func TestProvisionDeviceEsperaOutroJobDoMesmoDevice(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour})
	// Outro job do device 42 com a trava (um add_device demorado).
	release, ok, err := lockDevice(ctx, c.pool, 42)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok2, err := lockDevice(ctx, c.pool, 42)
	require.NoError(t, err)
	require.False(t, ok2, "um job por device")

	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	evento(ctx, t, c, "trava", "dcim.device", 42, nil)
	var snoozed int
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'provision_device' AND state = 'scheduled' AND attempt = 0`).Scan(&snoozed) == nil && snoozed == 1
	}, 20*time.Second, 100*time.Millisecond, "adiado enquanto o outro roda")
	assert.Empty(t, fp.calls())
	release()
}

func TestEventoDeIPProvisionaODevice(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	_, err := c.RecordWebhook(ctx, store.InsertWebhookEventParams{RequestID: "ip", Model: "ipam.ipaddress", Event: "updated", ObjectID: 7, Username: "noc"},
		&NetboxEventArgs{RequestID: "ip", Model: "ipam.ipaddress", Event: "updated", ObjectID: 7, DeviceID: 42})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, []int{42}, fp.calls())
}

func TestExclusaoQueFalhaAgendaARemocaoERemocaoNaoSePerde(t *testing.T) {
	fp := &fakeProvisioner{err: errors.New("librenms fora")}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: 0})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	evento(ctx, t, c, "del", "dcim.device", 42, &provision.Deleted{Name: "A"})
	// A remoção (carência 0 no teste) falha e se adia em vez de ser descartada.
	var state string
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT state FROM river_job WHERE kind = 'remove_device'`).Scan(&state) == nil && state == "scheduled" && fp.removedCount() > 0
	}, 30*time.Second, 200*time.Millisecond)
	var scheduledLater bool
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT scheduled_at > now() + interval '50 minutes' FROM river_job WHERE kind = 'remove_device'`).Scan(&scheduledLater))
	assert.True(t, scheduledLater, "nova tentativa em 1 h")
}

func (f *fakeProvisioner) removedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.removed)
}

func TestProvisionDeviceNaUltimaTentativaNaoEDescartado(t *testing.T) {
	fp := &fakeProvisioner{err: errors.New("librenms fora")}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	_, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 42}, &river.InsertOpts{MaxAttempts: 1})
	require.NoError(t, err)
	var later bool
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT state = 'scheduled' AND scheduled_at > now() + interval '50 minutes' FROM river_job WHERE kind = 'provision_device'`).Scan(&later) == nil && later
	}, 20*time.Second, 200*time.Millisecond, "adiado 1 h em vez de descartado")
	fp.mu.Lock()
	defer fp.mu.Unlock()
	assert.Equal(t, 1, fp.failed, "vira pendência")
}

func TestEventoComJobAdiadoGanhaAcompanhamento(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour, Debounce: time.Second})
	// O job do device foi adiado 1 h depois de esgotar as tentativas.
	res, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 42}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
	require.NoError(t, err)
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	evento(ctx, t, c, "tarde", "dcim.device", 42, nil)
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond, "a mudança não espera 1 h")
	var after int64
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT coalesce(max((args->>'after')::bigint), 0) FROM river_job WHERE kind = 'provision_device'`).Scan(&after))
	assert.Equal(t, res.Job.ID, after)
}

func TestR12_TrocaDeIPPendenteAgendaUmaConferencia(t *testing.T) {
	fp := &fakeProvisioner{out: provision.Outcome{Recheck: true}}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour, Debounce: time.Millisecond})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "ip1", "dcim.device", 42, nil)
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	evento(ctx, t, c, "ip2", "dcim.device", 42, nil)
	require.Eventually(t, func() bool { return len(fp.calls()) == 2 }, 20*time.Second, 100*time.Millisecond)
	var n int
	var later bool
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT count(*), coalesce(bool_and(scheduled_at > now() + interval '50 minutes'), false)
			FROM river_job WHERE kind = 'provision_device' AND (args->>'recheck')::bool AND state = 'scheduled'`).Scan(&n, &later) == nil && n == 1
	}, 10*time.Second, 100*time.Millisecond)
	assert.True(t, later, "confere de novo em 1 h (R12)")
	var total int
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'provision_device' AND (args->>'recheck')::bool`).Scan(&total))
	assert.Equal(t, 1, total, "uma conferência por device, mesmo com vários eventos")
}

func TestConferenciaQueRodaAgendaAProxima(t *testing.T) {
	fp := &fakeProvisioner{recheck: true, out: provision.Outcome{Provisioned: true, ScheduleRemoval: true}}
	pc := &fakePostCheck{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour, PostCheck: pc})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	res, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 42, Recheck: true}, &river.InsertOpts{
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
	require.NoError(t, err)
	var after int64
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT coalesce(max((args->>'after')::bigint), 0) FROM river_job
			WHERE kind = 'provision_device' AND (args->>'recheck')::bool AND state = 'scheduled'`).Scan(&after) == nil && after != 0
	}, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, res.Job.ID, after, "a próxima conferência não é engolida pela que está rodando")
	assert.Empty(t, fp.calls(), "a conferência não roda a tabela 3.3 (cadastro, descoberta)")
	assert.Empty(t, pc.calls(), "nem anuncia de novo no journal e no Telegram")
	var n int
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind IN ('remove_device', 'post_provision_check')`).Scan(&n))
	assert.Zero(t, n, "nem agenda remoção ou aviso")
}

func TestConferenciaFechadaNaoAgendaOutra(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	_, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 42, Recheck: true}, nil)
	require.NoError(t, err)
	var state string
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT state FROM river_job WHERE kind = 'provision_device'`).Scan(&state) == nil && state == "completed"
	}, 20*time.Second, 100*time.Millisecond)
	var n int
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'provision_device'`).Scan(&n))
	assert.Equal(t, 1, n, "a pendência fechou: a cadeia termina")
}

func TestTentarDeNovoAntecipaOJobAdiado(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, RemovalGrace: time.Hour})
	// Depois das tentativas, o job ficou para daqui a 1 h.
	_, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 42}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
	require.NoError(t, err)
	queued, err := c.EnqueueProvision(ctx, 42)
	require.NoError(t, err)
	assert.True(t, queued)
	var n int
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'provision_device'`).Scan(&n))
	assert.Equal(t, 1, n, "não duplica o job (R3)")
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond, "roda agora, não em 1 h")

	// Sem job na fila: enfileira um novo.
	queued, err = c.EnqueueProvision(ctx, 43)
	require.NoError(t, err)
	assert.True(t, queued)
}

func TestR3_SyncRepetidoNaoDuplica(t *testing.T) {
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: &fakeProvisioner{}, RemovalGrace: time.Hour})
	// Um evento do device 7 já deixou o job na fila (adiado pelo debounce).
	_, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: 7}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Minute),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
	require.NoError(t, err)
	n, err := queueProvisions(ctx, c.River, []int{5, 6, 7})
	require.NoError(t, err)
	assert.Equal(t, 2, n, "o 7 já estava na fila")
	n, err = queueProvisions(ctx, c.River, []int{5, 6, 7})
	require.NoError(t, err)
	assert.Zero(t, n, "a varredura seguinte não duplica")
	var total int
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'provision_device'`).Scan(&total))
	assert.Equal(t, 3, total)
}

func TestR12_SyncRespeitaConcorrencia(t *testing.T) {
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: &fakeProvisioner{}, RemovalGrace: time.Hour, Concurrency: 2})
	_, err := queueProvisions(ctx, c.River, []int{1, 2, 3})
	require.NoError(t, err)
	var queues []string
	rows, err := c.pool.Query(ctx, `SELECT DISTINCT queue FROM river_job WHERE kind = 'provision_device'`)
	require.NoError(t, err)
	for rows.Next() {
		var q string
		require.NoError(t, rows.Scan(&q))
		queues = append(queues, q)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{QueueProvision}, queues, "a fila provision limita quantos rodam juntos (provision.concurrency)")
}

func TestQueueProvisionsForaDeUmJob(t *testing.T) {
	n, err := QueueProvisions(t.Context(), []int{1})
	require.Error(t, err)
	assert.Zero(t, n)
	n, err = QueueProvisions(t.Context(), nil)
	require.NoError(t, err, "sem devices não precisa de cliente")
	assert.Zero(t, n)
}
