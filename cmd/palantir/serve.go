package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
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
	// readHeaderTimeout protege contra conexões lentas (slowloris).
	readHeaderTimeout = 10 * time.Second
)

func runServe(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("serve", stdout)
	var cf configFlags
	cf.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := cf.load()
	if err != nil {
		return err
	}
	log := newLogger(stdout, cfg.Env)

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("escutar em %s: %w", cfg.Listen, err)
	}
	return serve(ctx, cfg, log, ln)
}

// serve sobe API e workers no listener até o ctx ser cancelado (SIGINT/SIGTERM)
// e então desliga de forma graciosa.
func serve(ctx context.Context, cfg *config.Config, log *slog.Logger, ln net.Listener) error {
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		_ = ln.Close()
		return err
	}
	defer pool.Close()

	jc, err := jobs.NewClient(pool, cfg.Concurrency, log)
	if err != nil {
		_ = ln.Close()
		return err
	}
	if err := jc.Start(ctx); err != nil {
		_ = ln.Close()
		return err
	}

	gin.SetMode(gin.ReleaseMode)
	router := api.NewRouter(log)
	api.RegisterHealth(router, readinessChecks(cfg, pool))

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
	case serveErr = <-errCh:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	}

	log.InfoContext(ctx, "desligando")
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		serveErr = errors.Join(serveErr, fmt.Errorf("desligar http: %w", err))
	}
	if err := jc.Stop(sctx); err != nil {
		serveErr = errors.Join(serveErr, err)
	}
	return serveErr
}

// readinessChecks monta as verificações do /readyz: banco e as três ferramentas.
func readinessChecks(cfg *config.Config, pool *pgxpool.Pool) []api.Checker {
	client := &http.Client{Timeout: api.CheckTimeout}
	return []api.Checker{
		api.DBChecker{Pool: pool},
		api.HTTPChecker{CheckName: "netbox", URL: cfg.NetBox.URL, Client: client},
		api.HTTPChecker{CheckName: "netdisco", URL: cfg.Netdisco.URL, Client: client},
		api.HTTPChecker{CheckName: "librenms", URL: cfg.LibreNMS.URL, Client: client},
	}
}
