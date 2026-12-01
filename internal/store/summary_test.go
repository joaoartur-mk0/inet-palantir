package store_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func TestConsultasDoResumoDiario(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	since := pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}

	novo := pendencia(t, q, "import_sem_site", "SW-NOVO-01")
	pendencia(t, q, "import_sem_site", "SW-NOVO-02")
	velho := pendencia(t, q, "import_duplicado", "SW-VELHO")
	_, err = pool.Exec(ctx, "UPDATE pending_items SET first_seen = now() - interval '3 days' WHERE id = $1", velho.ID)
	require.NoError(t, err)
	_, err = q.SetPendingException(ctx, store.SetPendingExceptionParams{ID: novo.ID, DecidedBy: "chefe"})
	require.NoError(t, err)
	require.NoError(t, q.InsertProvisioningLog(ctx, store.InsertProvisioningLogParams{NetboxID: 1, Target: "librenms", Action: "ensure", Mode: "dry-run", Result: "skipped", Detail: []byte(`{}`)}))
	require.NoError(t, q.InsertProvisioningLog(ctx, store.InsertProvisioningLogParams{NetboxID: 1, Target: "netbox", Action: "decommission", Mode: "apply", Result: "ok", Detail: []byte(`{}`)}))
	_, err = q.InsertImportRun(ctx, store.InsertImportRunParams{StartedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}, Mode: "apply", Scope: "all",
		FailedSources: []string{}, Summary: []byte(`{"mudancas":5,"gravadas":4,"nao_gravadas":1}`)})
	require.NoError(t, err)

	byKind, err := q.SummaryNewPendingByKind(ctx, since)
	require.NoError(t, err)
	assert.Equal(t, []store.SummaryNewPendingByKindRow{{Kind: "import_sem_site", Total: 2}}, byKind, "a pendência de 3 dias não é nova")
	samples, err := q.SummaryNewPendingSamples(ctx, store.SummaryNewPendingSamplesParams{Since: since, PerKind: 1})
	require.NoError(t, err)
	assert.Len(t, samples, 1, "um exemplo por tipo")
	dec, err := q.SummaryDecisions(ctx, since)
	require.NoError(t, err)
	assert.Equal(t, []store.SummaryDecisionsRow{{Status: "exception", DecidedBy: "chefe", Total: 1}}, dec)
	open, err := q.SummaryOpenPending(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, open)
	prov, err := q.SummaryProvisioning(ctx, since)
	require.NoError(t, err)
	assert.Equal(t, []store.SummaryProvisioningRow{{Target: "librenms", Action: "ensure", Mode: "dry-run", Result: "skipped", Total: 1}}, prov, "sem os marcos de saída")
	runs, err := q.SummaryRuns(ctx, since)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.EqualValues(t, 5, runs[0].Changes)
	assert.EqualValues(t, 4, runs[0].Applied)
	assert.EqualValues(t, 1, runs[0].Failed)
}
