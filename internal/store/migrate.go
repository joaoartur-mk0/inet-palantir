package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/joaoartur-mk0/inet-palantir/migrations"
)

const (
	// migrationLockKey identifica o lock consultivo de palantir migrate.
	migrationLockKey int64 = 0x5041_4C41_4E54_4952 // "PALANTIR"
	// defaultMigrateTimeout limita a operação inteira de Migrate (espera pelo
	// lock e migrações) quando o ctx não traz prazo; palantir migrate usa o
	// mesmo valor.
	defaultMigrateTimeout = 5 * time.Minute
	// lockCloseTimeout limita o fechamento da conexão do lock, que o libera.
	lockCloseTimeout = 10 * time.Second
	// gooseTable é a tabela de controle padrão do goose.
	gooseTable = "goose_db_version"
	// riverTable é a tabela de controle do River.
	riverTable = "river_migration"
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
	pool, err := Open(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("conectar ao banco: %w", err)
	}
	return pool, nil
}

// Migrate aplica as migrações do River e depois as do Palantir (embutidas no
// binário). É idempotente: rodar de novo num banco atualizado não muda nada.
//
// Um lock consultivo do PostgreSQL cobre as duas etapas e serializa execuções
// simultâneas. O lock fica numa conexão dedicada, fora do pool, para que quem
// espera o lock não ocupe conexões de que o dono do lock precisa. A operação
// inteira, inclusive a espera pelo lock, é limitada pelo prazo de ctx ou, sem
// prazo, por defaultMigrateTimeout.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (MigrateResult, error) {
	var res MigrateResult
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultMigrateTimeout)
		defer cancel()
	}

	lockConn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig) // Config() já devolve cópia
	if err != nil {
		return res, fmt.Errorf("conectar para o lock de migração: %w", err)
	}
	defer func() {
		// Fechar a conexão libera o lock de sessão.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockCloseTimeout)
		defer cancel()
		_ = lockConn.Close(cctx)
	}()
	if err := New(lockConn).AcquireMigrationLock(ctx, migrationLockKey); err != nil {
		return res, fmt.Errorf("obter lock de migração: %w", err)
	}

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

	p, db, err := newGoose(pool)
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

// SchemaStatus diz o que falta aplicar no banco.
type SchemaStatus struct {
	PalantirMissing []int64 // versões do Palantir esperadas e não aplicadas (inclui lacunas)
	RiverMissing    []int64 // versões do River esperadas e não aplicadas

	palantirGap bool
}

// Pending informa se falta aplicar alguma migração. Versões aplicadas que o
// binário não conhece (banco mais novo, caso de rollback) não contam.
func (s SchemaStatus) Pending() bool { return len(s.PalantirMissing) > 0 || len(s.RiverMissing) > 0 }

// HasGap informa se falta uma versão do Palantir mais antiga que outra já
// aplicada. O goose recusa aplicar fora de ordem: exige correção manual.
func (s SchemaStatus) HasGap() bool { return s.palantirGap }

// SchemaChecker confere, só lendo, se o banco tem todas as migrações que o
// binário espera. Não usa o goose nem o River em tempo de consulta: compara as
// versões embutidas no binário com as tabelas de controle das duas
// bibliotecas, com SELECT simples, sem lock e sem DDL.
type SchemaChecker struct {
	q                *Queries
	palantirExpected []int64
	riverExpected    []int64

	mu      sync.Mutex
	okUntil time.Time // resultado "nada pendente" reaproveitado até aqui
}

// schemaOKTTL é por quanto tempo um "nada pendente" é reaproveitado, para que
// sondas frequentes do /readyz não repitam as consultas.
const schemaOKTTL = 30 * time.Second

// NewSchemaChecker lista as versões embutidas no binário. Não acessa o banco.
func NewSchemaChecker(pool *pgxpool.Pool) (*SchemaChecker, error) {
	p, db, err := newGoose(pool)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var palantir []int64
	for _, s := range p.ListSources() {
		palantir = append(palantir, s.Version)
	}
	rm, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return nil, fmt.Errorf("preparar migrações do river: %w", err)
	}
	var river []int64
	for _, m := range rm.AllVersions() {
		river = append(river, int64(m.Version))
	}
	return &SchemaChecker{q: New(pool), palantirExpected: palantir, riverExpected: river}, nil
}

// Check lê o estado das migrações. Um "nada pendente" é reaproveitado por
// schemaOKTTL; falhas e pendências são sempre consultadas de novo.
func (c *SchemaChecker) Check(ctx context.Context) (SchemaStatus, error) {
	c.mu.Lock()
	cached := time.Now().Before(c.okUntil)
	c.mu.Unlock()
	if cached {
		return SchemaStatus{}, nil
	}
	st, err := c.check(ctx)
	if err == nil && !st.Pending() {
		c.mu.Lock()
		c.okUntil = time.Now().Add(schemaOKTTL)
		c.mu.Unlock()
	}
	return st, err
}

func (c *SchemaChecker) check(ctx context.Context) (SchemaStatus, error) {
	var st SchemaStatus
	palantir, err := c.applied(ctx, gooseTable, c.q.GooseAppliedVersions)
	if err != nil {
		return st, fmt.Errorf("ler migrações do palantir: %w", err)
	}
	river, err := c.applied(ctx, riverTable, c.q.RiverAppliedVersions)
	if err != nil {
		return st, fmt.Errorf("ler migrações do river: %w", err)
	}
	st.PalantirMissing = missing(c.palantirExpected, palantir)
	if len(st.PalantirMissing) > 0 && len(palantir) > 0 && st.PalantirMissing[0] < slices.Max(palantir) {
		st.palantirGap = true
	}
	st.RiverMissing = missing(c.riverExpected, river)
	return st, nil
}

// applied lê as versões aplicadas; tabela de controle ausente = nada aplicado.
func (c *SchemaChecker) applied(ctx context.Context, table string, list func(context.Context) ([]int64, error)) ([]int64, error) {
	exists, err := c.q.TableExists(ctx, table)
	if err != nil || !exists {
		return nil, err
	}
	return list(ctx)
}

func missing(expected, applied []int64) []int64 {
	var out []int64
	for _, v := range expected {
		if !slices.Contains(applied, v) {
			out = append(out, v)
		}
	}
	return out
}

// newGoose cria o provider do goose sobre o pool. Fechar o *sql.DB devolvido
// não fecha o pool.
func newGoose(pool *pgxpool.Pool) (*goose.Provider, *sql.DB, error) {
	db := stdlib.OpenDBFromPool(pool)
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("preparar migrações do palantir: %w", err)
	}
	return p, db, nil
}
