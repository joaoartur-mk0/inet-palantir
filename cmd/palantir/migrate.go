package main

import (
	"context"
	"fmt"
	"io"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func runMigrate(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("migrate", stdout)
	var cf configFlags
	cf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	// Só o banco interessa: migrate não exige os segredos das ferramentas,
	// para o esquema poder ser migrado antes de eles existirem.
	db, err := config.LoadDatabase(cf.config)
	if err != nil {
		return err
	}
	log := newLogger(stdout, db.Env)

	ctx, cancel := context.WithTimeout(ctx, store.MigrateTimeout)
	defer cancel()

	pool, err := store.Connect(ctx, db.DatabaseURL)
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
