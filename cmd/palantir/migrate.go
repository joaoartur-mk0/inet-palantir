package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// migrateTimeout limita a duração de palantir migrate.
const migrateTimeout = 5 * time.Minute

func runMigrate(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("migrate", stdout)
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

	ctx, cancel := context.WithTimeout(ctx, migrateTimeout)
	defer cancel()

	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	res, err := store.Migrate(ctx, pool)
	if err != nil {
		return fmt.Errorf("migrar banco: %w", err)
	}
	log.InfoContext(ctx, "migrações aplicadas",
		"river", res.River, "palantir", res.Palantir,
		"atualizado", len(res.River) == 0 && len(res.Palantir) == 0)
	return nil
}
