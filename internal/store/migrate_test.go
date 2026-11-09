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

func TestMigrateEmBancoVazioCriaTodasAsTabelas(t *testing.T) {
	ctx, pool := novoPool(t)

	pendente, err := store.HasPending(ctx, pool)
	require.NoError(t, err)
	assert.True(t, pendente, "banco vazio deve ter migração pendente")

	res, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	assert.NotEmpty(t, res.River, "migrações do river aplicadas")
	assert.Equal(t, []int64{1}, res.Palantir)

	for _, tabela := range []string{
		"observed_snapshots", "id_map", "pending_items", "vlan_paths",
		"provisioning_log", "findings", "webhook_events", "river_job",
	} {
		var existe bool
		err := pool.QueryRow(ctx,
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = $1)", tabela,
		).Scan(&existe)
		require.NoError(t, err)
		assert.True(t, existe, "tabela %s", tabela)
	}

	pendente, err = store.HasPending(ctx, pool)
	require.NoError(t, err)
	assert.False(t, pendente)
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
