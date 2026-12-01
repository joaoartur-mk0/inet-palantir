package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func pendencia(t *testing.T, q *store.Queries, kind, key string) store.PendingItem {
	t.Helper()
	require.NoError(t, q.UpsertPendingItem(t.Context(), store.UpsertPendingItemParams{Kind: kind, ObjectKey: key, ObservedValue: []byte(`{}`), Source: "import"}))
	items, err := q.PendingItemsByObject(t.Context(), []string{key})
	require.NoError(t, err)
	require.Len(t, items, 1)
	return items[0]
}

func TestExcecaoEReaberturaDePendencia(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	p := pendencia(t, q, "import_duplicado", "SW-01")

	n, err := q.SetPendingException(ctx, store.SetPendingExceptionParams{ID: p.ID, DecidedBy: "chefe"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	got, err := q.GetPendingItem(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, "exception", got.Status)
	assert.Equal(t, "chefe", *got.DecidedBy)

	// O reconcile vê o problema de novo: a exceção continua (R3).
	require.NoError(t, q.UpsertPendingItem(ctx, store.UpsertPendingItemParams{Kind: "import_duplicado", ObjectKey: "SW-01", ObservedValue: []byte(`{}`), Source: "import"}))
	n, err = q.ResolveStalePendingItems(ctx, store.ResolveStalePendingItemsParams{KindPrefix: "import_", Seen: []string{}})
	require.NoError(t, err)
	assert.Zero(t, n, "exceção não fecha sozinha")
	got, err = q.GetPendingItem(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, "exception", got.Status)

	// Exceção de novo não muda nada; reabrir volta para open.
	n, err = q.SetPendingException(ctx, store.SetPendingExceptionParams{ID: p.ID, DecidedBy: "outro"})
	require.NoError(t, err)
	assert.Zero(t, n)
	n, err = q.ReopenPendingItem(ctx, store.ReopenPendingItemParams{ID: p.ID, DecidedBy: "chefe"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	got, err = q.GetPendingItem(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, "open", got.Status)
}

func TestOverrideGuardaSiteERoleSemApagarOOutro(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	site, role := "pop-centro", "switch"
	require.NoError(t, q.UpsertImportOverride(ctx, store.UpsertImportOverrideParams{Device: "SW-NOVO-01", Site: &site, DecidedBy: "chefe"}))
	require.NoError(t, q.UpsertImportOverride(ctx, store.UpsertImportOverrideParams{Device: "SW-NOVO-01", Role: &role, DecidedBy: "outro"}))
	ov, err := q.ListImportOverrides(ctx)
	require.NoError(t, err)
	require.Len(t, ov, 1)
	assert.Equal(t, "pop-centro", *ov[0].Site)
	assert.Equal(t, "switch", *ov[0].Role)
	assert.Equal(t, "outro", ov[0].DecidedBy)
	assert.Error(t, q.UpsertImportOverride(ctx, store.UpsertImportOverrideParams{Device: "SW-NOVO-02", DecidedBy: "chefe"}), "sem site nem role")

	p := pendencia(t, q, "import_sem_site", "SW-NOVO-01")
	n, err := q.MarkPendingApplied(ctx, store.MarkPendingAppliedParams{ID: p.ID, DecidedBy: "chefe"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = q.MarkPendingApplied(ctx, store.MarkPendingAppliedParams{ID: p.ID, DecidedBy: "chefe"})
	require.NoError(t, err)
	assert.Zero(t, n, "aplicada uma vez só (R3)")
}
