package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// A consulta lê a tabela do River, cujo esquema o sqlc só conhece por uma
// cópia mínima: este teste confere que ela vale contra a tabela real.
func TestLatestJobsLeOUltimoDeCadaTipoNaTabelaDoRiver(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	for _, sql := range []string{
		`INSERT INTO river_job (kind, args, state, max_attempts, finalized_at) VALUES ('reconcile', '{}', 'completed', 1, now())`,
		`INSERT INTO river_job (kind, args, state, max_attempts, errors) VALUES ('reconcile', '{}', 'retryable', 1,
			ARRAY['{"error":"primeiro","attempt":1}'::jsonb, '{"error":"netbox fora","attempt":2}'::jsonb])`,
		`INSERT INTO river_job (kind, args, state, max_attempts) VALUES ('provision_device', '{}', 'available', 5)`,
	} {
		_, err := pool.Exec(ctx, sql)
		require.NoError(t, err)
	}
	jobs, err := store.New(pool).LatestJobs(ctx)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	assert.Equal(t, "provision_device", jobs[0].Kind)
	assert.Equal(t, "available", jobs[0].State)
	assert.Empty(t, jobs[0].LastError)
	assert.Equal(t, "reconcile", jobs[1].Kind)
	assert.Equal(t, "retryable", jobs[1].State)
	assert.Equal(t, "netbox fora", jobs[1].LastError)
}

func TestDeviceImportRowsNaoMisturaDevicesComNomeParecido(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	run := novaExecucao(t, q, "dry-run")
	var rows []store.InsertImportRowsParams
	for i, obj := range []string{"SW-1", "SW-1|ge1", "SW-10", "SW-10|ge1", "SW_1", "XSW-1|ge1"} {
		rows = append(rows, store.InsertImportRowsParams{RunID: run, Seq: int32(i), Sheet: "devices", Object: obj, Field: "serial", Action: "criar"}) //nolint:gosec // i pequeno
	}
	_, err = q.InsertImportRows(ctx, rows)
	require.NoError(t, err)

	got, err := q.DeviceImportRows(ctx, store.DeviceImportRowsParams{RunID: run, Device: "SW-1", MaxRows: 100})
	require.NoError(t, err)
	var objs []string
	for _, r := range got {
		objs = append(objs, r.Object)
	}
	assert.Equal(t, []string{"SW-1", "SW-1|ge1"}, objs)
}
