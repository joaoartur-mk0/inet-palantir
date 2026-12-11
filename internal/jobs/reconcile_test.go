package jobs

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

type fakeReconciler struct {
	mu       sync.Mutex
	triggers []string
	err      error
}

func (f *fakeReconciler) Reconcile(_ context.Context, trigger string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.triggers = append(f.triggers, trigger)
	return f.err
}

func (f *fakeReconciler) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.triggers...)
}

func clienteComReconcile(t *testing.T, rec *Reconciling) (context.Context, *Client) {
	t.Helper()
	ctx, pool, _ := novoCliente(t)
	prov := &Provisioning{Service: &fakeProvisioner{}, RemovalGrace: time.Hour, Debounce: time.Hour}
	c, err := NewClient(pool, config.Defaults().Concurrency, slog.New(slog.DiscardHandler), prov, rec, nil)
	require.NoError(t, err)
	return ctx, c
}

func TestReconcileAgendadoRodaNoIntervalo(t *testing.T) {
	fr := &fakeReconciler{}
	ctx, c := clienteComReconcile(t, &Reconciling{Service: fr, Interval: time.Second, JobTimeout: time.Minute})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	require.Eventually(t, func() bool { return len(fr.calls()) > 0 }, 45*time.Second, 200*time.Millisecond)
	assert.Equal(t, ReconcileScheduled, fr.calls()[0])
}

func TestEventoDoNetBoxAgendaUmReconcile(t *testing.T) {
	fr := &fakeReconciler{}
	ctx, c := clienteComReconcile(t, &Reconciling{Service: fr, EventDelay: time.Hour, JobTimeout: time.Minute})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "e1", "dcim.interface", 9, nil)
	evento(ctx, t, c, "e2", "dcim.cable", 10, nil)
	evento(ctx, t, c, "e3", "dcim.device", 42, nil)
	contar := func() int {
		var n int
		_ = c.pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'netbox_event' AND state = 'completed'`).Scan(&n)
		return n
	}
	require.Eventually(t, func() bool { return contar() == 3 }, 20*time.Second, 100*time.Millisecond)
	var n int
	var later bool
	var trigger string
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT count(*), bool_and(scheduled_at > now() + interval '50 minutes'), max(args->>'trigger')
		FROM river_job WHERE kind = 'reconcile'`).Scan(&n, &later, &trigger))
	assert.Equal(t, 1, n, "os eventos da janela viram um ciclo só")
	assert.True(t, later, "depois da espera (EventDelay)")
	assert.Equal(t, ReconcileEvent, trigger)
	assert.Empty(t, fr.calls(), "nada roda antes da espera")
}

func TestReconcileComOutroCicloSeAdia(t *testing.T) {
	fr := &fakeReconciler{err: ErrReconcileBusy}
	ctx, c := clienteComReconcile(t, &Reconciling{Service: fr, JobTimeout: time.Minute})
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	_, err := c.River.Insert(ctx, ReconcileArgs{Trigger: ReconcileEvent}, nil)
	require.NoError(t, err)
	var state string
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT state FROM river_job WHERE kind = 'reconcile'`).Scan(&state) == nil &&
			state == "scheduled" && len(fr.calls()) == 1
	}, 20*time.Second, 100*time.Millisecond, "adiado, não descartado")
}

func TestR12_ReconcileComPrazoPorCiclo(t *testing.T) {
	w := &reconcileWorker{rec: &Reconciling{JobTimeout: 7 * time.Minute}}
	assert.Equal(t, 7*time.Minute, w.Timeout(&river.Job[ReconcileArgs]{}))
	opts := ReconcileArgs{}.InsertOpts()
	assert.Equal(t, 1, opts.MaxAttempts, "o próximo ciclo agendado cobre uma falha")
	assert.NotEmpty(t, opts.UniqueOpts.ByState, "um reconcile por vez")
}

func TestEventoComReconcileRodandoGanhaAcompanhamento(t *testing.T) {
	fr := &fakeReconciler{}
	ctx, c := clienteComReconcile(t, &Reconciling{Service: fr, EventDelay: time.Hour, JobTimeout: time.Minute})
	// Um reconcile "rodando", que pode ter lido o NetBox antes do evento.
	res, err := c.River.Insert(ctx, ReconcileArgs{Trigger: ReconcileScheduled}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	_, err = c.pool.Exec(ctx, `UPDATE river_job SET state = 'running', attempted_at = now(), attempt = 1 WHERE id = $1`, res.Job.ID)
	require.NoError(t, err)
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })

	evento(ctx, t, c, "durante", "dcim.interface", 9, nil)
	var after int64
	require.Eventually(t, func() bool {
		return c.pool.QueryRow(ctx, `SELECT coalesce(max((args->>'after')::bigint), 0) FROM river_job WHERE kind = 'reconcile'`).Scan(&after) == nil && after != 0
	}, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, res.Job.ID, after, "ciclo de acompanhamento depois do que está rodando")
}

func TestSincronizarNaoEAbsorvidoPeloAgendado(t *testing.T) {
	rec := &fakeReconciler{}
	ctx, c := clienteComReconcile(t, &Reconciling{Service: rec})
	// Um reconcile agendado já está na fila.
	_, err := c.River.Insert(ctx, ReconcileArgs{Trigger: ReconcileScheduled}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	queued, err := c.EnqueueSync(ctx)
	require.NoError(t, err)
	assert.True(t, queued, "o pedido do portal não se perde no agendado")
	queued, err = c.EnqueueSync(ctx)
	require.NoError(t, err)
	assert.False(t, queued, "uma sincronização por vez")
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	require.Eventually(t, func() bool { return len(rec.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, []string{ReconcileSync}, rec.calls())
}
