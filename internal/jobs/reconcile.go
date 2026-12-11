package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Gatilhos do job reconcile (import_runs.trigger).
const (
	ReconcileScheduled = "reconcile-agendado"
	ReconcileEvent     = "reconcile-evento"
)

// ErrReconcileBusy: outro ciclo de importação ou reconcile está rodando. O
// job se adia em vez de falhar.
var ErrReconcileBusy = errors.New("outro ciclo de importação ou reconcile em andamento")

// Reconciler roda um ciclo de reconcile (M4.1); trigger vai para a
// execução registrada. Devolve ErrReconcileBusy com outro ciclo rodando.
type Reconciler interface {
	Reconcile(ctx context.Context, trigger string) error
}

// Reconciling liga o job reconcile ao serve (M4.1).
type Reconciling struct {
	Service Reconciler
	// Interval é schedules.reconcile: o ciclo agendado.
	Interval time.Duration
	// EventDelay é a espera entre um evento do NetBox e o ciclo que ele
	// dispara; os eventos da janela viram um ciclo só.
	EventDelay time.Duration
	// JobTimeout é reconcile.job_timeout (R12).
	JobTimeout time.Duration
}

// DefaultReconcileEventDelay é a espera padrão depois de um evento (seção 6.1).
const DefaultReconcileEventDelay = 2 * time.Minute

// busyRetry é a espera de um ciclo que encontrou outro rodando.
const busyRetry = 30 * time.Second

// reconcileStates: um reconcile por vez, ainda por rodar ou rodando. O
// agendado e os de evento se juntam, e um ciclo demorado não acumula
// outros atrás dele.
var reconcileStates = []rivertype.JobState{
	rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateScheduled,
}

// ReconcileArgs é o job reconcile. Trigger fica fora da unicidade: o
// agendado e o de evento são o mesmo ciclo.
type ReconcileArgs struct {
	Trigger string `json:"trigger"`
	// After é o reconcile que estava rodando quando o evento chegou: ele
	// pode ter lido o NetBox antes da mudança, então um ciclo de
	// acompanhamento roda depois (um por ciclo em execução).
	After int64 `json:"after,omitempty" river:"unique"`
	// Sync: o ciclo pedido pelo Sincronizar do portal (M4.9), que também
	// põe na fila os devices com pendência de provisionamento. Fica na
	// unicidade: um agendado na fila não absorve o pedido.
	Sync bool `json:"sync,omitempty" river:"unique"`
}

// Kind é o nome do job no River.
func (ReconcileArgs) Kind() string { return "reconcile" }

// InsertOpts: fila default, uma tentativa (o próximo ciclo agendado cobre
// uma falha) e um reconcile por vez.
func (ReconcileArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: reconcileStates}}
}

type reconcileWorker struct {
	river.WorkerDefaults[ReconcileArgs]
	rec *Reconciling
	log *slog.Logger
}

func (w *reconcileWorker) Work(ctx context.Context, job *river.Job[ReconcileArgs]) error {
	err := w.rec.Service.Reconcile(ctx, job.Args.Trigger)
	if errors.Is(err, ErrReconcileBusy) {
		w.log.InfoContext(ctx, "reconcile adiado: outro ciclo em andamento", "trigger", job.Args.Trigger)
		return river.JobSnooze(busyRetry)
	}
	return err
}

// Timeout: prazo de cada ciclo (R12).
func (w *reconcileWorker) Timeout(*river.Job[ReconcileArgs]) time.Duration {
	return w.rec.JobTimeout
}

// reconcilePeriodic é o ciclo agendado, a cada Interval.
func reconcilePeriodic(rec *Reconciling) *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(rec.Interval),
		func() (river.JobArgs, *river.InsertOpts) { return ReconcileArgs{Trigger: ReconcileScheduled}, nil }, nil)
}

// scheduleReconcile agenda o ciclo depois de um evento do NetBox. Com um
// reconcile já por rodar, o evento entra nele (unicidade).
func scheduleReconcile(ctx context.Context, client *river.Client[pgx.Tx], rec *Reconciling) error {
	if rec == nil {
		return nil
	}
	delay := rec.EventDelay
	if delay <= 0 {
		delay = DefaultReconcileEventDelay
	}
	opts := &river.InsertOpts{ScheduledAt: time.Now().Add(delay)}
	res, err := client.Insert(ctx, ReconcileArgs{Trigger: ReconcileEvent}, opts)
	if err == nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning {
		// O reconcile que absorveu o evento já está rodando e pode ter lido o
		// NetBox antes da mudança: um ciclo de acompanhamento roda depois.
		_, err = client.Insert(ctx, ReconcileArgs{Trigger: ReconcileEvent, After: res.Job.ID}, opts)
	}
	return err
}

// ReconcileManual é o gatilho do reconcile pedido no portal.
const ReconcileManual = "reconcile-manual"

// EnqueueReconcile põe um reconcile pedido no portal na fila. Devolve
// false se já havia um na fila ou rodando (um reconcile por vez).
func (c *Client) EnqueueReconcile(ctx context.Context) (bool, error) {
	res, err := c.River.Insert(ctx, ReconcileArgs{Trigger: ReconcileManual}, nil)
	if err != nil {
		return false, fmt.Errorf("enfileirar reconcile: %w", err)
	}
	return !res.UniqueSkippedAsDuplicate, nil
}

// ReconcileSync é o gatilho do Sincronizar do portal (M4.9).
const ReconcileSync = "sincronizar"

// EnqueueSync põe na fila o ciclo do Sincronizar do portal (M4.9): o
// reconcile com a varredura de provisionamento, inclusive dos devices com
// pendência de provisionamento. Devolve false se já havia um na fila ou
// rodando.
func (c *Client) EnqueueSync(ctx context.Context) (bool, error) {
	res, err := c.River.Insert(ctx, ReconcileArgs{Trigger: ReconcileSync, Sync: true}, nil)
	if err != nil {
		return false, fmt.Errorf("enfileirar sincronização: %w", err)
	}
	return !res.UniqueSkippedAsDuplicate, nil
}
