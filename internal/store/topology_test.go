package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func TestFotoDaTopologiaGuardaSoAUltima(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	for _, p := range []string{`{"devices":[{"name":"A"}]}`, `{"devices":[{"name":"B"}]}`} {
		require.NoError(t, q.ReplaceTopologySnapshot(ctx, store.ReplaceTopologySnapshotParams{Payload: []byte(p), DeviceCount: 1}))
	}
	got, err := q.LatestTopologySnapshot(ctx)
	require.NoError(t, err)
	assert.JSONEq(t, `{"devices":[{"name":"B"}]}`, string(got.Payload))
	id, err := q.LatestTopologySnapshotID(ctx)
	require.NoError(t, err)
	assert.Equal(t, got.ID, id)
	var n int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM observed_snapshots WHERE source = 'topologia'").Scan(&n))
	assert.Equal(t, 1, n, "o banco não cresce a cada ciclo")
}
