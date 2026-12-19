package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

func novoPool(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := store.Connect(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return ctx, pool
}

// checkSchema cria um verificador novo (sem o cache de resultado) e consulta.
func checkSchema(ctx context.Context, t *testing.T, pool *pgxpool.Pool) (store.SchemaStatus, error) {
	t.Helper()
	c, err := store.NewSchemaChecker(pool)
	require.NoError(t, err)
	return c.Check(ctx)
}

func TestMigrateEmBancoVazioCriaTodasAsTabelas(t *testing.T) {
	ctx, pool := novoPool(t)

	st, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.True(t, st.Pending(), "banco vazio deve ter migração pendente")

	res, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	assert.NotEmpty(t, res.River, "migrações do river aplicadas")
	assert.Equal(t, []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17}, res.Palantir)

	for _, tabela := range []string{
		"observed_snapshots", "id_map", "pending_items", "vlan_paths",
		"provisioning_log", "findings", "webhook_events", "import_runs", "import_rows", "portal_devices", "device_credentials", "netdisco_auth_state", "netdisco_auth_entries", "river_job",
	} {
		var existe bool
		err := pool.QueryRow(ctx,
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = $1)", tabela,
		).Scan(&existe)
		require.NoError(t, err)
		assert.True(t, existe, "tabela %s", tabela)
	}

	st, err = checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.False(t, st.Pending(), "%+v", st)
}

func TestCheckSchemaNaoAlteraOBanco(t *testing.T) {
	ctx, pool := novoPool(t)

	_, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)

	var tabelas int
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&tabelas))
	assert.Zero(t, tabelas, "o /readyz não pode criar tabelas")
}

func TestCheckSchemaDetectaMigracaoPendenteDoRiver(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)

	// Simula binário com River mais novo que o banco.
	_, err = pool.Exec(ctx, "DELETE FROM river_migration WHERE version = (SELECT max(version) FROM river_migration)")
	require.NoError(t, err)

	st, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.True(t, st.Pending())
	assert.Len(t, st.RiverMissing, 1)
}

func TestCheckSchemaDetectaMigracaoDoPalantirFaltando(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)

	// Lacuna: o banco tem versões mais novas, mas não a 1.
	_, err = pool.Exec(ctx, "DELETE FROM goose_db_version WHERE version_id = 1")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, true)")
	require.NoError(t, err)

	st, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.True(t, st.Pending())
	assert.Equal(t, []int64{1}, st.PalantirMissing)
	assert.True(t, st.HasGap())
}

func TestCheckSchemaReversaoRegistradaComoNaoAplicada(t *testing.T) {
	ctx, pool := novoPool(t)
	res, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	last := res.Palantir[len(res.Palantir)-1]

	// API antiga do goose: a reversão da última migração grava uma linha nova
	// com is_applied = false.
	_, err = pool.Exec(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES ($1, false)", last)
	require.NoError(t, err)

	st, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.Equal(t, []int64{last}, st.PalantirMissing)
	assert.False(t, st.HasGap())
}

func TestCheckSchemaBancoMaisNovoQueOBinarioNaoEPendencia(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)

	// Rollback: o banco tem migrações que este binário não conhece.
	_, err = pool.Exec(ctx, "INSERT INTO river_migration (line, version) VALUES ('main', 9999)")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, true)")
	require.NoError(t, err)

	st, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.False(t, st.Pending(), "%+v", st)
}

func TestMigrateConcorrenteComPoolMinimoNaoTrava(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	// Pool de uma conexão: quem espera o lock não pode ocupar a conexão de
	// que o dono do lock precisa.
	cfg, err := pgxpool.ParseConfig(storetest.NewDB(t))
	require.NoError(t, err)
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	errs := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := store.Migrate(ctx, pool)
			errs <- err
		}()
	}
	for range 3 {
		require.NoError(t, <-errs)
	}
	st, err := checkSchema(ctx, t, pool)
	require.NoError(t, err)
	assert.False(t, st.Pending())
}

func TestR3_MigrateDuasVezesNaoMudaNada(t *testing.T) {
	ctx, pool := novoPool(t)

	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	res, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	assert.Empty(t, res.River)
	assert.Empty(t, res.Palantir)
}

func TestR3_UpsertIDMapIdempotente(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	nb := int32(10)
	primeiro, err := q.UpsertIDMap(ctx, store.UpsertIDMapParams{
		Kind: "device", CanonicalKey: "RB-CENTRO-01", NetboxID: &nb,
	})
	require.NoError(t, err)

	// Mesmos valores: mesma linha, updated_at preservado.
	segundo, err := q.UpsertIDMap(ctx, store.UpsertIDMapParams{
		Kind: "device", CanonicalKey: "RB-CENTRO-01", NetboxID: &nb,
	})
	require.NoError(t, err)
	assert.Equal(t, primeiro.ID, segundo.ID)
	assert.Equal(t, primeiro.UpdatedAt, segundo.UpdatedAt)

	// Valor novo complementa; nulo não apaga o que já se sabia.
	lnms := int32(77)
	terceiro, err := q.UpsertIDMap(ctx, store.UpsertIDMapParams{
		Kind: "device", CanonicalKey: "RB-CENTRO-01", LibrenmsID: &lnms,
	})
	require.NoError(t, err)
	assert.Equal(t, primeiro.ID, terceiro.ID)
	require.NotNil(t, terceiro.NetboxID)
	assert.Equal(t, nb, *terceiro.NetboxID)
	require.NotNil(t, terceiro.LibrenmsID)
	assert.Equal(t, lnms, *terceiro.LibrenmsID)

	var linhas int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM id_map").Scan(&linhas))
	assert.Equal(t, 1, linhas)
}

func TestHistoricoDeFindingsEPendencias(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)

	insFinding := "INSERT INTO findings (kind, severity, object_key, resolved_at) VALUES ('collect_failed', 'warning', 'RB-01', $1)"
	_, err = pool.Exec(ctx, insFinding, time.Now())
	require.NoError(t, err, "ocorrência resolvida")
	_, err = pool.Exec(ctx, insFinding, nil)
	require.NoError(t, err, "volta a acontecer: linha nova, o histórico fica")
	_, err = pool.Exec(ctx, insFinding, nil)
	require.Error(t, err, "só um aberto por chave")

	insPending := "INSERT INTO pending_items (kind, object_key, source, status) VALUES ('cable_missing', 'SW-01|ge1', 'netdisco', $1)"
	for _, st := range []string{"resolved", "applied", "open"} {
		_, err = pool.Exec(ctx, insPending, st)
		require.NoError(t, err, st)
	}
	_, err = pool.Exec(ctx, insPending, "exception")
	require.Error(t, err, "exceção aceita conta como aberta")

	var n int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM findings WHERE object_key = 'RB-01'").Scan(&n))
	assert.Equal(t, 2, n)
}
