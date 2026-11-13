package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func TestR3_PendenciasDaImportacaoIdempotentes(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	item := store.UpsertPendingItemParams{Kind: "import_sem_site", ObjectKey: "DEV-04", ObservedValue: []byte(`{"detalhe":"a"}`), Source: "import"}
	require.NoError(t, q.UpsertPendingItem(ctx, item))
	item.ObservedValue = []byte(`{"detalhe":"b"}`)
	require.NoError(t, q.UpsertPendingItem(ctx, item))
	require.NoError(t, q.UpsertPendingItem(ctx, store.UpsertPendingItemParams{Kind: "import_sem_role", ObjectKey: "DEV-05", Source: "import"}))
	// Pendência de outro fluxo não é fechada pela importação.
	require.NoError(t, q.UpsertPendingItem(ctx, store.UpsertPendingItemParams{Kind: "vlan_mismatch", ObjectKey: "X", Source: "reconcile"}))

	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pending_items WHERE kind = 'import_sem_site'`).Scan(&n))
	assert.Equal(t, 1, n, "rodar de novo não duplica")
	var detail string
	require.NoError(t, pool.QueryRow(ctx, `SELECT observed_value->>'detalhe' FROM pending_items WHERE object_key = 'DEV-04'`).Scan(&detail))
	assert.Equal(t, "b", detail)

	// DEV-05 sumiu desta execução: fechado. DEV-04 continua aberto.
	var closed int64
	closed, err = q.ResolveStalePendingItems(ctx, store.ResolveStalePendingItemsParams{KindPrefix: "import_", Seen: []string{"import_sem_site|DEV-04"}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), closed)
	var status string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM pending_items WHERE object_key = 'DEV-05'`).Scan(&status))
	assert.Equal(t, "resolved", status)
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM pending_items WHERE object_key = 'X'`).Scan(&status))
	assert.Equal(t, "open", status)

	// Volta a acontecer depois de resolvido: linha nova, o histórico fica.
	require.NoError(t, q.UpsertPendingItem(ctx, store.UpsertPendingItemParams{Kind: "import_sem_role", ObjectKey: "DEV-05", Source: "import"}))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pending_items WHERE object_key = 'DEV-05'`).Scan(&n))
	assert.Equal(t, 2, n)
}

func TestR11_FindingCollectFailed(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	imp := []byte(`{"erro":"timeout","origem":"import"}`)
	for range 2 {
		require.NoError(t, q.UpsertFinding(ctx, store.UpsertFindingParams{Kind: "collect_failed", Severity: "warning", ObjectKey: "DEV-01", Detail: imp}))
	}
	require.NoError(t, q.UpsertFinding(ctx, store.UpsertFindingParams{Kind: "collect_failed", Severity: "warning", ObjectKey: "DEV-02", Detail: imp}))
	// Aberto por outro fluxo (coleta direta): a importação não fecha.
	require.NoError(t, q.UpsertFinding(ctx, store.UpsertFindingParams{Kind: "collect_failed", Severity: "warning", ObjectKey: "DEV-03",
		Detail: []byte(`{"origem":"collector"}`)}))
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM findings WHERE resolved_at IS NULL`).Scan(&n))
	assert.Equal(t, 3, n)

	var closed int64
	closed, err = q.ResolveStaleFindings(ctx, store.ResolveStaleFindingsParams{Kind: "collect_failed", Origin: "import", Seen: []string{"DEV-01"}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), closed, "só o DEV-02")
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM findings WHERE resolved_at IS NULL`).Scan(&n))
	assert.Equal(t, 2, n)
}
