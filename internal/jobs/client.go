package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// Filas do River (desenvolvimento.md, seção 6.1).
const (
	QueueDefault = river.QueueDefault
	QueueObserve = "observe"
	QueueCollect = "collect"
	// QueueProvision é a fila dos jobs que gravam no LibreNMS e no
	// Netdisco, com provision.concurrency (R12).
	QueueProvision = "provision"
)

// softStopTimeout é quanto os jobs em andamento têm para terminar no desligamento.
const softStopTimeout = 30 * time.Second

// Client envolve o cliente River do Palantir.
type Client struct {
	River   *river.Client[pgx.Tx]
	pool    *pgxpool.Pool
	log     *slog.Logger
	working bool

	// lock serializa Start e Stop. É um canal, e não um mutex, para Stop
	// desistir no próprio prazo se um Start estiver preso esperando o banco.
	lock    chan struct{}
	started bool
	// stopped é marcado por Stop antes de esperar o lock: um Start preso
	// que termina depois do desligamento para o River na hora.
	stopped atomic.Bool
}

// errStopped: Start depois de Stop (desligamento em andamento).
var errStopped = errors.New("jobs já desligados")

// registerWorkers adiciona os workers de cada job e devolve quantos foram
// registrados. Sem prov, os de provisionamento ficam de fora; sem rec, o
// reconcile.
func registerWorkers(workers *river.Workers, prov *Provisioning, rec *Reconciling, sum *Summarizing, pool *pgxpool.Pool, log *slog.Logger) int {
	n := 0
	if sum != nil {
		river.AddWorker(workers, &summaryWorker{sum: sum})
		n++
	}
	if prov != nil {
		n += addProvisionWorkers(workers, prov, rec, pool, log)
	}
	if rec != nil {
		river.AddWorker(workers, &reconcileWorker{rec: rec, log: log})
		n++
	}
	return n
}

// NewClient cria o cliente River. A fila collect usa concurrency.collectors
// para limitar a carga na rede (R12). prov liga os jobs de provisionamento
// (0.4), rec o reconcile agendado e por evento (0.5) e sum o resumo
// diário (0.5); sem nenhum worker
// registrado, o cliente só insere jobs e não processa filas.
func NewClient(pool *pgxpool.Pool, conc config.Concurrency, log *slog.Logger, prov *Provisioning, rec *Reconciling, sum *Summarizing) (*Client, error) {
	workers := river.NewWorkers()
	n := registerWorkers(workers, prov, rec, sum, pool, log)

	cfg := &river.Config{
		Logger:          log.With("component", "river"),
		SoftStopTimeout: softStopTimeout,
	}
	if n > 0 {
		cfg.Workers = workers
		cfg.Queues = map[string]river.QueueConfig{
			QueueDefault: {MaxWorkers: 10},
			QueueObserve: {MaxWorkers: 2},
			QueueCollect: {MaxWorkers: conc.Collectors},
		}
		if prov != nil {
			cfg.Queues[QueueProvision] = river.QueueConfig{MaxWorkers: max(prov.Concurrency, 1)}
			if prov.Retry {
				cfg.PeriodicJobs = append(cfg.PeriodicJobs, retryPeriodic(prov))
			}
			if prov.DeviceAuth != nil {
				cfg.PeriodicJobs = append(cfg.PeriodicJobs, deviceAuthPeriodic(prov.DeviceAuth))
			}
		}
		if rec != nil && rec.Interval > 0 {
			cfg.PeriodicJobs = append(cfg.PeriodicJobs, reconcilePeriodic(rec))
		}
		if sum != nil {
			cfg.PeriodicJobs = append(cfg.PeriodicJobs, summaryPeriodic(sum))
		}
	}

	rc, err := river.NewClient(riverpgxv5.New(pool), cfg)
	if err != nil {
		return nil, fmt.Errorf("criar cliente river: %w", err)
	}
	return &Client{River: rc, pool: pool, log: log, working: n > 0, lock: make(chan struct{}, 1)}, nil
}

// Working informa se o cliente processa filas (há workers registrados).
func (c *Client) Working() bool { return c.working }

// Start inicia o processamento das filas. Sem workers, não faz nada.
// Chamar de novo depois de iniciado não faz nada.
func (c *Client) Start(ctx context.Context) error {
	if !c.working {
		c.log.InfoContext(ctx, "nenhum job registrado; river apenas insere jobs")
		return nil
	}
	c.lock <- struct{}{}
	defer func() { <-c.lock }()
	if c.stopped.Load() {
		return errStopped
	}
	if c.started {
		return nil
	}
	if err := c.River.Start(ctx); err != nil {
		return fmt.Errorf("iniciar river: %w", err)
	}
	if c.stopped.Load() {
		// O desligamento começou enquanto o início esperava o banco.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lateStopTimeout)
		defer cancel()
		_ = c.River.Stop(sctx)
		return errStopped
	}
	c.started = true
	return nil
}

// lateStopTimeout limita a parada de um River que iniciou depois de Stop.
const lateStopTimeout = 5 * time.Second

// StartRetrying inicia o processamento e, se o banco não responder, tenta
// de novo a cada every até conseguir ou ctx acabar (R12: com intervalo).
// O serve continua de pé, e o /readyz mostra o banco fora. O River roda
// com um contexto sem o cancelamento de ctx: a parada é só por Stop.
func (c *Client) StartRetrying(ctx context.Context, every time.Duration) {
	for {
		err := c.Start(context.WithoutCancel(ctx))
		if err == nil || errors.Is(err, errStopped) {
			return
		}
		c.log.WarnContext(ctx, "jobs parados: o banco não respondeu; tentando de novo", "erro", err.Error(), "em", every.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Stop encerra o processamento: para de buscar jobs, espera os em andamento
// e, depois de SoftStopTimeout, cancela o contexto dos que restarem. Retorna
// quando todos terminam ou quando o prazo de ctx estoura; neste caso, um job
// que ignora o cancelamento continua rodando até o processo sair.
func (c *Client) Stop(ctx context.Context) error {
	if !c.working {
		return nil
	}
	c.stopped.Store(true)
	select {
	case c.lock <- struct{}{}:
		defer func() { <-c.lock }()
	case <-ctx.Done():
		return fmt.Errorf("parar river: um início em andamento não terminou: %w", ctx.Err())
	}
	if !c.started {
		return nil
	}
	if err := c.River.Stop(ctx); err != nil {
		return fmt.Errorf("parar river: %w", err)
	}
	return nil
}
