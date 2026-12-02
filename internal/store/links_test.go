package store_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func TestAusenciaDasConexoes(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	require.NoError(t, q.MarkLinksAbsent(ctx, []string{"cable:1", "cable:2", "wireless:7"}))
	_, err = pool.Exec(ctx, "UPDATE link_absences SET first_missing = now() - interval '25 hours' WHERE link_key IN ('cable:1', 'wireless:7')")
	require.NoError(t, err)
	// Ausente de novo: a primeira ausência não muda.
	require.NoError(t, q.MarkLinksAbsent(ctx, []string{"cable:1"}))

	before := pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}
	old, err := q.LinksAbsentSince(ctx, before)
	require.NoError(t, err)
	assert.Equal(t, []string{"cable:1", "wireless:7"}, old)

	// Vista de novo: sai.
	n, err := q.ClearLinkAbsences(ctx, []string{"cable:1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	// Fora da lista acompanhada (sumiu do NetBox): sai.
	n, err = q.PruneLinkAbsences(ctx, []string{"cable:1", "cable:2"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	old, err = q.LinksAbsentSince(ctx, pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"cable:2"}, old)
}
