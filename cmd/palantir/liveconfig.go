package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
)

// refreshTimeout limita a releitura das configurações no começo de um job.
const refreshTimeout = 10 * time.Second

// liveConfig é a configuração do serve que acompanha o banco (M4.10): com
// config_storage: database, Refresh relê os grupos de configuração no
// começo de cada ciclo ou job, e um modo trocado no portal vale no ciclo
// seguinte, sem reiniciar. Com file, ou sem banco, é sempre a
// configuração da subida. Uma falha na releitura mantém a última
// configuração válida, com aviso no log (R11).
type liveConfig struct {
	mu   sync.Mutex
	cur  *config.Config
	pool *pgxpool.Pool
	log  *slog.Logger
}

func newLiveConfig(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) *liveConfig {
	return &liveConfig{cur: cfg, pool: pool, log: log.With("component", "configuracao")}
}

// Current devolve a configuração vigente, sem reler.
func (l *liveConfig) Current() *config.Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cur
}

// Set troca a configuração vigente (a gravada pelo portal).
func (l *liveConfig) Set(cfg *config.Config) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cur = cfg
}

// Refresh relê os grupos do banco e devolve a configuração vigente.
func (l *liveConfig) Refresh(ctx context.Context) *config.Config {
	cur := l.Current()
	if l.pool == nil || cur.Storage != config.StorageDatabase {
		return cur
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	next := *cur
	if err := confstore.LoadSettings(ctx, l.pool, &next, nil, l.log); err != nil {
		l.log.WarnContext(ctx, "configuração do banco não relida; segue a última válida", "erro", err.Error())
		return cur
	}
	if err := next.Validate(); err != nil {
		l.log.WarnContext(ctx, "configuração do banco inválida; segue a última válida", "erro", err.Error())
		return cur
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur != cur {
		return l.cur // trocada pelo portal enquanto relia
	}
	if next.Modes != cur.Modes {
		l.log.InfoContext(ctx, "modos trocados pela configuração do banco", "import", next.Modes.Import, "reconcile", next.Modes.Reconcile,
			"provision", next.Modes.Provision, "approve_pending", next.Modes.ApprovePending)
	}
	l.cur = &next
	return l.cur
}

// approveMode lê modes.approve_pending vigente (portal).
func (l *liveConfig) approveMode() model.Mode {
	return l.Refresh(context.Background()).Modes.ApprovePending
}

// liveProvisioner aplica a cada job o modo e a carência vigentes ao
// provision.Service (R2, R8).
type liveProvisioner struct {
	live *liveConfig
	base *provision.Service
}

var _ jobs.Provisioner = liveProvisioner{}

func (p liveProvisioner) svc(ctx context.Context) *provision.Service {
	cfg := p.live.Refresh(ctx)
	s := *p.base
	s.Mode = cfg.Modes.Provision
	s.Grace = cfg.Provision.RemovalGrace
	s.RetryMax = cfg.Provision.RetryMax
	if !cfg.Netdisco.DeviceAuth.Enabled {
		s.DeviceAuth = nil // device_auth manual: o discover não espera
	}
	return &s
}

func (p liveProvisioner) Provision(ctx context.Context, netboxID int, del *provision.Deleted) (provision.Outcome, error) {
	return p.svc(ctx).Provision(ctx, netboxID, del)
}

func (p liveProvisioner) Failed(ctx context.Context, netboxID int, cause error) error {
	return p.svc(ctx).Failed(ctx, netboxID, cause)
}

func (p liveProvisioner) Remove(ctx context.Context, netboxID int, del *provision.Deleted, since time.Time) (time.Duration, error) {
	return p.svc(ctx).Remove(ctx, netboxID, del, since)
}

// Purge é a cascata da exclusão pelo portal, no modo vigente.
func (p liveProvisioner) Purge(ctx context.Context, netboxID int, del *provision.Deleted) error {
	return p.svc(ctx).Purge(ctx, netboxID, del)
}

func (p liveProvisioner) RecheckIP(ctx context.Context, netboxID int) (bool, error) {
	return p.svc(ctx).RecheckIP(ctx, netboxID)
}

// livePostCheck aplica a cada conferência o modo vigente (R2).
type livePostCheck struct {
	live *liveConfig
	base *provision.PostCheck
}

var _ jobs.PostChecker = livePostCheck{}

func (p livePostCheck) Run(ctx context.Context, netboxID int) error {
	c := *p.base
	c.Mode = p.live.Refresh(ctx).Modes.Provision
	return c.Run(ctx, netboxID)
}
