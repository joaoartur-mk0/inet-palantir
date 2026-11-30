package store_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func linhas(run int64, n int) []store.InsertImportRowsParams {
	rows := make([]store.InsertImportRowsParams, 0, n)
	for i := range n {
		sheet := "devices"
		if i%2 == 1 {
			sheet = "interfaces"
		}
		rows = append(rows, store.InsertImportRowsParams{RunID: run, Seq: int32(i), Sheet: sheet, Object: "DEV-01", Field: "serial", //nolint:gosec // i pequeno
			Netbox: "A", Netdisco: "B", Librenms: "B", Chosen: "B", Rule: "R9", Action: "atualizar"})
	}
	return rows
}

func novaExecucao(t *testing.T, q *store.Queries, mode string) int64 {
	t.Helper()
	id, err := q.InsertImportRun(t.Context(), store.InsertImportRunParams{
		StartedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}, Mode: mode, Scope: "all",
		FailedSources: []string{}, Summary: []byte(`{"criar":1}`),
	})
	require.NoError(t, err)
	return id
}

func TestExecucaoDaImportacaoGravaLinhasEmOrdem(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	run := novaExecucao(t, q, "dry-run")
	n, err := q.InsertImportRows(ctx, linhas(run, 500))
	require.NoError(t, err)
	assert.Equal(t, int64(500), n, "gravação em lote (COPY)")

	got, err := q.ListImportRows(ctx, run)
	require.NoError(t, err)
	require.Len(t, got, 500)
	for i, r := range got {
		assert.Equal(t, int32(i), r.Seq, "na ordem em que foram geradas") //nolint:gosec // i pequeno
	}
	r, err := q.GetImportRun(ctx, run)
	require.NoError(t, err)
	assert.Equal(t, "dry-run", r.Mode)
	assert.True(t, r.FinishedAt.Valid)
}

func TestR3_ReimportarCriaNovaExecucaoSemDuplicar(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	a := novaExecucao(t, q, "apply")
	_, err = q.InsertImportRows(ctx, linhas(a, 3))
	require.NoError(t, err)
	b := novaExecucao(t, q, "apply")
	_, err = q.InsertImportRows(ctx, linhas(b, 3))
	require.NoError(t, err)

	ra, err := q.ListImportRows(ctx, a)
	require.NoError(t, err)
	rb, err := q.ListImportRows(ctx, b)
	require.NoError(t, err)
	assert.Len(t, ra, 3, "a execução anterior não muda")
	assert.Len(t, rb, 3, "a nova tem as próprias linhas, sem duplicar")
	_, err = q.InsertImportRows(ctx, linhas(a, 1))
	assert.Error(t, err, "a mesma linha na mesma execução é recusada")
}

func TestRetencaoDaImportacaoApagaAsExecucoesAntigasComAsLinhas(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	var ids []int64
	for range 5 {
		id := novaExecucao(t, q, "dry-run")
		_, err := q.InsertImportRows(ctx, linhas(id, 2))
		require.NoError(t, err)
		ids = append(ids, id)
	}
	deleted, err := q.DeleteOldImportRuns(ctx, 3)
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted)

	runs, err := q.ListImportRuns(ctx, 10)
	require.NoError(t, err)
	require.Len(t, runs, 3)
	assert.Equal(t, ids[4], runs[0].ID, "a mais recente primeiro")
	var orphans int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM import_rows WHERE run_id = ANY($1)`, ids[:2]).Scan(&orphans))
	assert.Zero(t, orphans, "as linhas vão junto")
}
