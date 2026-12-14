package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// ProvisionRetryArgs é o job provision_retry (M4.11): põe na fila o
// provision_device dos devices do inventário com tentativa vencida, para
// que todo device cadastrado chegue ao LibreNMS e ao Netdisco sem depender
// de evento do NetBox.
type ProvisionRetryArgs struct{}

// Kind é o nome do job no River.
func (ProvisionRetryArgs) Kind() string { return "provision_retry" }

// InsertOpts: fila provision, um por vez; a próxima rodada repete o que
// esta não fez.
func (ProvisionRetryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueProvision, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByState: activeStates}}
}

// Padrões do provision_retry.
const (
	// DefaultRetryEvery é o intervalo entre rodadas (R12).
	DefaultRetryEvery = 5 * time.Minute
	// retryBatch limita os devices de uma rodada.
	retryBatch   = 200
	retryTimeout = time.Minute
)

type provisionRetryWorker struct {
	river.WorkerDefaults[ProvisionRetryArgs]
	prov *Provisioning
	pool *pgxpool.Pool
	log  *slog.Logger
}

func (w *provisionRetryWorker) Timeout(*river.Job[ProvisionRetryArgs]) time.Duration {
	return retryTimeout
}

// Work tira da agenda as tentativas vencidas e enfileira os
// provision_device na mesma transação: ou as duas coisas, ou nenhuma.
func (w *provisionRetryWorker) Work(ctx context.Context, _ *river.Job[ProvisionRetryArgs]) error {
	client := river.ClientFromContext[pgx.Tx](ctx)
	n, total := 0, 0
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		ids, err := store.New(tx).TakeDueInventoryRetries(ctx, store.TakeDueInventoryRetriesParams{Kinds: w.prov.RetryKinds, MaxRows: retryBatch})
		if err != nil {
			return fmt.Errorf("ler as tentativas vencidas: %w", err)
		}
		total = len(ids)
		for _, id := range ids {
			res, err := client.InsertTx(ctx, tx, ProvisionDeviceArgs{NetBoxID: int(id)},
				&river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
			if err != nil {
				return fmt.Errorf("enfileirar provision_device %d: %w", id, err)
			}
			if !res.UniqueSkippedAsDuplicate {
				n++
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("provision_retry: %w", err)
	}
	if total > 0 {
		w.log.InfoContext(ctx, "provision_retry: tentativas enfileiradas", "vencidas", total, "enfileiradas", n)
	}
	return nil
}

func retryPeriodic(prov *Provisioning) *river.PeriodicJob {
	every := prov.RetryEvery
	if every <= 0 {
		every = DefaultRetryEvery
	}
	return river.NewPeriodicJob(river.PeriodicInterval(every),
		func() (river.JobArgs, *river.InsertOpts) { return ProvisionRetryArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
