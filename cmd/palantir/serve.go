package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

const (
	// shutdownTimeout limita o desligamento gracioso (HTTP e jobs).
	shutdownTimeout = 45 * time.Second
	// jobsRetryInterval é a espera entre tentativas de iniciar os jobs
	// quando o banco não responde.
	jobsRetryInterval = 10 * time.Second
	// poolCloseTimeout limita a espera pelo fechamento do pool quando uma
	// requisição ou job preso ainda segura conexão.
	poolCloseTimeout = 5 * time.Second
	// readHeaderTimeout protege contra conexões lentas (slowloris).
	readHeaderTimeout = 10 * time.Second
)

func runServe(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("serve", stdout)
	var cf configFlags
	cf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	log := newLogger(stdout, cfg.Env)

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("escutar em %s: %w", cfg.Listen, err)
	}
	return serve(ctx, cfg, log, ln, &cf)
}

// serve sobe API e workers no listener até o ctx ser cancelado (SIGINT/SIGTERM)
// e então desliga de forma graciosa.
// files são os arquivos de configuração, para a troca de credenciais pelo
// portal; nil a desliga.
func serve(ctx context.Context, cfg *config.Config, log *slog.Logger, ln net.Listener, files *configFlags) error {
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		_ = ln.Close()
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), poolCloseTimeout)
		defer cancel()
		closePoolWithin(cctx, log, pool)
	}()

	schema, err := store.NewSchemaChecker(pool)
	if err != nil {
		_ = ln.Close()
		return err
	}
	clients, err := newSourceClients(cfg, log, roleServe)
	if err != nil {
		_ = ln.Close()
		return err
	}

	creds, err := deviceCredentials(pool, files)
	if err != nil {
		_ = ln.Close()
		return err
	}
	live := newLiveConfig(cfg, pool, log)
	prov := provisioning(live, pool, clients, creds, log)
	cascade := newCascader(pool, clients, prov.Service.(liveProvisioner), live, creds, log)
	jc, err := jobs.NewClient(pool, cfg.Concurrency, log, prov, reconciling(live, pool, clients, cascade, log), summarizing(live, pool, log))
	if err != nil {
		_ = ln.Close()
		return err
	}
	// O desligamento dos jobs é controlado só por jc.Stop (com o prazo de
	// shutdownTimeout): StartRetrying passa ao River um contexto sem
	// cancelamento, e o comportamento não depende de SoftStopTimeout. Com o
	// banco fora, o serve sobe assim mesmo e os jobs começam quando ele
	// voltar.
	go jc.StartRetrying(ctx, jobsRetryInterval)

	gin.SetMode(gin.ReleaseMode)
	router := api.NewRouter(log)
	if err := router.SetTrustedProxies(trustedProxies(cfg)); err != nil {
		_ = ln.Close()
		return fmt.Errorf("trusted_proxies: %w", err)
	}
	api.RegisterHealth(router, readinessChecks(pool, schema, clients))
	api.RegisterWebhook(router, webhookConfig(cfg, jc, log))
	restart, restartCh := restarter()
	if err := registerPortal(router, cfg, pool, log, portalDeps{clients: clients, jc: jc, files: files, restart: restart, live: live, cascade: cascade, creds: creds}); err != nil {
		_ = ln.Close()
		return err
	}
	switch {
	case cfg.Portal.Auth.Mode == config.PortalAuthBasic && len(cfg.Portal.Sources) == 0:
		log.WarnContext(ctx, "portal.auth.mode: basic com portal.sources vazio: o login do portal fica aberto a qualquer origem; limite à rede do NOC")
	case len(cfg.Portal.Sources) == 0:
		log.WarnContext(ctx, "portal.sources vazio: o portal aceita qualquer origem autenticada pelo proxy")
	}
	if cfg.Portal.Auth.Mode == config.PortalAuthBasic {
		log.InfoContext(ctx, "portal com login próprio (portal.auth.mode: basic)", "usuarios", len(cfg.Secrets.PortalUsers))
	}
	if len(cfg.NetBox.WebhookSources) == 0 {
		log.WarnContext(ctx, "netbox.webhook_sources vazio: todo webhook do netbox será recusado")
	}

	srv := &http.Server{
		Handler:           router,
		ReadHeaderTimeout: readHeaderTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	log.InfoContext(ctx, "palantir no ar", "listen", ln.Addr().String(), "commit", commit)

	var serveErr error
	select {
	case <-ctx.Done():
	case <-restartCh:
		serveErr = errRestartRequested
	case serveErr = <-errCh:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	}

	log.InfoContext(ctx, "desligando")
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	// HTTP e jobs desligam em paralelo, cada um com o prazo inteiro.
	var wg sync.WaitGroup
	var httpErr, jobsErr error
	wg.Go(func() { httpErr = srv.Shutdown(sctx) })
	wg.Go(func() { jobsErr = jc.Stop(sctx) })
	wg.Wait()
	if httpErr != nil {
		serveErr = errors.Join(serveErr, fmt.Errorf("desligar http: %w", httpErr))
	}
	if jobsErr != nil {
		serveErr = errors.Join(serveErr, jobsErr)
	}
	return serveErr
}

// closePoolWithin fecha o pool sem esperar além do prazo de ctx por conexões
// ainda em uso; o processo sai em seguida.
func closePoolWithin(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool) {
	done := make(chan struct{})
	go func() {
		pool.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		log.WarnContext(ctx, "pool do banco não fechou no prazo; saindo assim mesmo")
	}
}

// externalCheckTTL: sondas frequentes no /readyz reaproveitam o último
// resultado das ferramentas externas por este tempo (R12). Variável só para
// os testes poderem desligar o cache.
var externalCheckTTL = 10 * time.Second

// readinessChecks monta as verificações do /readyz: banco e as três
// ferramentas. As ferramentas com cliente usam uma leitura autenticada
// (docs/apis/*/README.md, "Saúde").
func readinessChecks(pool *pgxpool.Pool, schema *store.SchemaChecker, c *sourceClients) []api.Checker {
	return []api.Checker{
		api.DBChecker{Pool: pool, Schema: schema},
		// Ferramentas externas: informativas no /readyz (decisão de
		// 2026-11-11); só com ?strict=1 derrubam o status.
		api.Optional(api.NewCachedChecker(api.FuncChecker{CheckName: "netbox", Fn: c.netbox.Ping}, externalCheckTTL)),
		api.Optional(api.NewCachedChecker(api.FuncChecker{CheckName: "netdisco", Fn: c.netdisco.Ping}, externalCheckTTL)),
		api.Optional(api.NewCachedChecker(api.FuncChecker{CheckName: "librenms", Fn: c.librenms.Ping}, externalCheckTTL)),
	}
}
