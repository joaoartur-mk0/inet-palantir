package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// reconcileService é o jobs.Reconciler do serve: roda o ciclo da importação
// no modo modes.reconcile, sem planilhas em disco (ficam no banco, ADR
// 0007), e registra a execução com o gatilho do job.
type reconcileService struct {
	cfg     *config.Config
	clients *sourceClients
	db      importStore
	log     *slog.Logger
}

var _ jobs.Reconciler = reconcileService{}

func (s reconcileService) Reconcile(ctx context.Context, trigger string) error {
	mode := s.cfg.Modes.Reconcile
	log := s.log.With("component", "reconcile", "mode", string(mode), "trigger", trigger)
	r, err := importCycle(ctx, s.cfg, log, s.clients, s.db, cycleOpts{mode: mode, startedAt: time.Now(), trigger: trigger, skipCSV: true, dedupe: automaticTriggers})
	if errors.Is(err, errCycleBusy) {
		return jobs.ErrReconcileBusy
	}
	if r != nil {
		log.InfoContext(ctx, "reconcile concluído", "execucao", r.runID, "mudancas", len(r.res.Plan.Changes),
			"gravadas", len(r.applied.Applied), "nao_gravadas", len(r.applied.Failed), "nao_resolvidos", len(r.res.Unresolved))
	}
	return err
}

// reconciling liga o job reconcile do serve (M4.1): a cada
// schedules.reconcile e 2 minutos depois de cada evento do NetBox.
func reconciling(cfg *config.Config, pool *pgxpool.Pool, clients *sourceClients, log *slog.Logger) *jobs.Reconciling {
	return &jobs.Reconciling{
		Service:    reconcileService{cfg: cfg, clients: clients, db: pgImportStore{Queries: store.New(pool), pool: pool}, log: log},
		Interval:   cfg.Schedules.Reconcile,
		EventDelay: jobs.DefaultReconcileEventDelay,
		JobTimeout: cfg.Reconcile.JobTimeout,
	}
}
