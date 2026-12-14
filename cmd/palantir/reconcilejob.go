package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// reconcileService é o jobs.Reconciler do serve: roda o ciclo da importação
// no modo modes.reconcile, sem planilhas em disco (ficam no banco, ADR
// 0007), e registra a execução com o gatilho do job.
type reconcileService struct {
	cfg *config.Config
	// live, se não for nil, relê a configuração do banco a cada ciclo
	// (M4.10); senão vale cfg.
	live    *liveConfig
	clients *sourceClients
	db      importStore
	log     *slog.Logger
	// queue enfileira o provisionamento da varredura (M4.9).
	queue queueProvisions
	// skip lê os devices que a varredura dos gatilhos automáticos não põe
	// na fila agora; o Sincronizar põe todos.
	skip func(ctx context.Context) ([]int32, error)
	// rec grava o inventário de provisionamento (M4.11); nil não grava.
	rec *provision.StoreRecorder
}

// provisionPendingKinds são as pendências de provisionamento de um device
// (chave netbox-device:<id>): o reconcile agendado não as tenta de novo.
var provisionPendingKinds = []string{provision.PendingBlocked, provision.PendingFailed, provision.PendingIPChanged,
	provision.PendingDisableFailed, provision.PendingRemoveFailed, provision.PendingLibreNMSOrphan}

// syncRetryAfter é quanto a varredura automática espera para pedir de novo
// o cadastro ou a descoberta de um device que continua faltando: um device
// que a ferramenta não consegue cadastrar (SNMP sem resposta para o
// Netdisco, provisionamento em dry-run) não é sondado nem anunciado no
// Telegram a cada ciclo.
const syncRetryAfter = 24 * time.Hour

// provisionSkips devolve os devices que a varredura automática pula: com
// pendência de provisionamento aberta ou em exceção, ou com cadastro ou
// descoberta pedidos há menos de syncRetryAfter.
func provisionSkips(q *store.Queries) func(ctx context.Context) ([]int32, error) {
	return func(ctx context.Context) ([]int32, error) {
		pend, err := q.DevicesWithProvisionPending(ctx, provisionPendingKinds)
		if err != nil {
			return nil, fmt.Errorf("ler as pendências de provisionamento: %w", err)
		}
		recent, err := q.DevicesProvisionedSince(ctx, pgtype.Timestamptz{Time: time.Now().Add(-syncRetryAfter), Valid: true})
		if err != nil {
			return nil, fmt.Errorf("ler o provisionamento recente: %w", err)
		}
		return append(pend, recent...), nil
	}
}

// syncQueue é a fila da varredura do ciclo: no Sincronizar, todos os
// devices; nos outros gatilhos, sem os de provisionSkips.
func (s reconcileService) syncQueue(trigger string) queueProvisions {
	if s.queue == nil || trigger == jobs.ReconcileSync || s.skip == nil {
		return s.queue
	}
	return func(ctx context.Context, ids []int) (int, error) {
		skip, err := s.skip(ctx)
		if err != nil {
			return 0, err
		}
		out := make(map[int]bool, len(skip))
		for _, id := range skip {
			out[int(id)] = true
		}
		kept := slices.DeleteFunc(slices.Clone(ids), func(id int) bool { return out[id] })
		return s.queue(ctx, kept)
	}
}

// inventory grava a situação que o ciclo vê de cada device, com o modo
// do provisionamento vigente.
func (s reconcileService) inventory(mode model.Mode) observeInventory {
	if s.rec == nil {
		return nil
	}
	return func(ctx context.Context, nb []model.Device, libre, nd *model.Observation) error {
		present := make([]int32, 0, len(nb))
		for _, o := range provision.Classify(nb, libre, nd, mode) {
			if err := s.rec.ObserveInventory(ctx, o); err != nil {
				return err
			}
			present = append(present, int32(o.NetBoxID)) // #nosec G115 -- validado em ObserveInventory
		}
		if len(present) == 0 {
			return nil // NetBox sem devices: nada é marcado excluído por engano
		}
		if _, err := s.rec.Q.MarkInventoryDeleted(ctx, present); err != nil {
			return fmt.Errorf("inventário: marcar excluídos: %w", err)
		}
		return nil
	}
}

var _ jobs.Reconciler = reconcileService{}

func (s reconcileService) Reconcile(ctx context.Context, trigger string) error {
	cfg := s.cfg
	if s.live != nil {
		cfg = s.live.Refresh(ctx)
	}
	mode := cfg.Modes.Reconcile
	log := s.log.With("component", "reconcile", "mode", string(mode), "trigger", trigger)
	r, err := importCycle(ctx, cfg, log, s.clients, s.db, cycleOpts{mode: mode, startedAt: time.Now(), trigger: trigger, skipCSV: true, dedupe: automaticTriggers, provision: s.syncQueue(trigger),
		inventory: s.inventory(cfg.Modes.Provision)})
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
func reconciling(live *liveConfig, pool *pgxpool.Pool, clients *sourceClients, log *slog.Logger) *jobs.Reconciling {
	q := store.New(pool)
	cfg := live.Current()
	return &jobs.Reconciling{
		Service: reconcileService{cfg: cfg, live: live, clients: clients, db: pgImportStore{Queries: q, pool: pool}, log: log,
			queue: jobs.QueueProvisions, skip: provisionSkips(q), rec: &provision.StoreRecorder{Q: q}},
		Interval:   cfg.Schedules.Reconcile,
		EventDelay: jobs.DefaultReconcileEventDelay,
		JobTimeout: cfg.Reconcile.JobTimeout,
	}
}
