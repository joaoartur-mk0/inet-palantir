package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/joaoartur-mk0/inet-palantir/migrations"
)

// MigrateResult lista as versões aplicadas nesta execução. Listas vazias
// significam que o banco já estava atualizado.
type MigrateResult struct {
	River    []int
	Palantir []int64
}

// Open cria o pool de conexões sem exigir que o banco esteja de pé: as
// conexões são abertas sob demanda. Usado pelo serve, que precisa subir mesmo
// com o banco fora para que o /readyz informe o problema.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("configurar conexão com o banco: %w", err)
	}
	return pool, nil
}

// Connect abre o pool de conexões e confere que o banco responde. A senha,
// quando existe, vem de PGPASSWORD ou ~/.pgpass (R10).
func Connect(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("configurar conexão com o banco: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("conectar ao banco: %w", err)
	}
	return pool, nil
}

// Migrate aplica as migrações do River e depois as do Palantir (embutidas no
// binário). É idempotente: rodar de novo num banco atualizado não muda nada.
// Um lock consultivo do PostgreSQL impede duas migrações do Palantir ao mesmo
// tempo.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (MigrateResult, error) {
	var res MigrateResult

	rm, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return res, fmt.Errorf("preparar migrações do river: %w", err)
	}
	rr, err := rm.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		return res, fmt.Errorf("migrar river: %w", err)
	}
	for _, v := range rr.Versions {
		res.River = append(res.River, v.Version)
	}

	p, db, err := newGoose(pool, true)
	if err != nil {
		return res, err
	}
	defer db.Close()
	applied, err := p.Up(ctx)
	if err != nil {
		return res, fmt.Errorf("migrar palantir: %w", err)
	}
	for _, r := range applied {
		res.Palantir = append(res.Palantir, r.Source.Version)
	}
	return res, nil
}

// HasPending informa se há migração do Palantir ainda não aplicada. Usado
// pelo /readyz: binário novo com banco antigo não está pronto.
func HasPending(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	p, db, err := newGoose(pool, false)
	if err != nil {
		return false, err
	}
	defer db.Close()
	pending, err := p.HasPending(ctx)
	if err != nil {
		return false, fmt.Errorf("verificar migrações pendentes: %w", err)
	}
	return pending, nil
}

// newGoose cria o provider do goose sobre o pool. Fechar o *sql.DB devolvido
// não fecha o pool.
func newGoose(pool *pgxpool.Pool, withLock bool) (*goose.Provider, *sql.DB, error) {
	db := stdlib.OpenDBFromPool(pool)
	var opts []goose.ProviderOption
	if withLock {
		locker, err := lock.NewPostgresSessionLocker()
		if err != nil {
			_ = db.Close()
			return nil, nil, fmt.Errorf("preparar lock de migração: %w", err)
		}
		opts = append(opts, goose.WithSessionLocker(locker))
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, opts...)
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("preparar migrações do palantir: %w", err)
	}
	return p, db, nil
}
