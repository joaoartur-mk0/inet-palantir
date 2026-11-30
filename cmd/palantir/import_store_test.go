package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

func TestRecordImportRunGravaTudoOuNada(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, closeDB, err := openImportStore(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	defer closeDB()
	pg := db.(pgImportStore)
	_, err = store.Migrate(ctx, pg.pool)
	require.NoError(t, err)

	run := store.InsertImportRunParams{StartedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}, Mode: "dry-run", Scope: "all", FailedSources: []string{}, Summary: []byte(`{}`)}
	row := store.InsertImportRowsParams{Seq: 0, Sheet: "devices", Object: "DEV-01", Field: "serial"}
	id, err := db.RecordImportRun(ctx, run, []store.InsertImportRowsParams{row, {Seq: 1, Sheet: "ips", Object: "DEV-01", Field: "ip"}})
	require.NoError(t, err)
	rows, err := pg.ListImportRows(ctx, id)
	require.NoError(t, err)
	assert.Len(t, rows, 2)

	// Linhas com seq repetido: a gravação falha e nem a execução fica.
	_, err = db.RecordImportRun(ctx, run, []store.InsertImportRowsParams{row, row})
	require.Error(t, err)
	runs, err := pg.ListImportRuns(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, runs, 1, "execução sem as linhas não é gravada")
}
