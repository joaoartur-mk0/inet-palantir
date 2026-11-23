package jobs

import (
	"context"
	"fmt"
	"log/slog"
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
)

// softStopTimeout é quanto os jobs em andamento têm para terminar no desligamento.
const softStopTimeout = 30 * time.Second

// Client envolve o cliente River do Palantir.
type Client struct {
	River   *river.Client[pgx.Tx]
	pool    *pgxpool.Pool
	log     *slog.Logger
	working bool
}

// registerWorkers adiciona os workers de cada job e devolve quantos foram
// registrados. Sem prov, os de provisionamento ficam de fora.
func registerWorkers(workers *river.Workers, prov *Provisioning, log *slog.Logger) int {
	n := 0
	if prov != nil {
		n += addProvisionWorkers(workers, prov, log)
	}
	return n
}

// NewClient cria o cliente River. A fila collect usa concurrency.collectors
// para limitar a carga na rede (R12). prov liga os jobs de provisionamento
// (0.4); sem nenhum worker registrado, o cliente só insere jobs e não
// processa filas.
func NewClient(pool *pgxpool.Pool, conc config.Concurrency, log *slog.Logger, prov *Provisioning) (*Client, error) {
	workers := river.NewWorkers()
	n := registerWorkers(workers, prov, log)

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
	}

	rc, err := river.NewClient(riverpgxv5.New(pool), cfg)
	if err != nil {
		return nil, fmt.Errorf("criar cliente river: %w", err)
	}
	return &Client{River: rc, pool: pool, log: log, working: n > 0}, nil
}

// Working informa se o cliente processa filas (há workers registrados).
func (c *Client) Working() bool { return c.working }

// Start inicia o processamento das filas. Sem workers, não faz nada.
func (c *Client) Start(ctx context.Context) error {
	if !c.working {
		c.log.InfoContext(ctx, "nenhum job registrado; river apenas insere jobs")
		return nil
	}
	if err := c.River.Start(ctx); err != nil {
		return fmt.Errorf("iniciar river: %w", err)
	}
	return nil
}

// Stop encerra o processamento: para de buscar jobs, espera os em andamento
// e, depois de SoftStopTimeout, cancela o contexto dos que restarem. Retorna
// quando todos terminam ou quando o prazo de ctx estoura; neste caso, um job
// que ignora o cancelamento continua rodando até o processo sair.
func (c *Client) Stop(ctx context.Context) error {
	if !c.working {
		return nil
	}
	if err := c.River.Stop(ctx); err != nil {
		return fmt.Errorf("parar river: %w", err)
	}
	return nil
}
