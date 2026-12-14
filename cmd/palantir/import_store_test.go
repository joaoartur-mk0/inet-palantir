package main

import (
	"context"
	"fmt"
	neturl "net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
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
	id, err := db.RecordImportRun(ctx, run, []store.InsertImportRowsParams{row, {Seq: 1, Sheet: "ips", Object: "DEV-01", Field: "ip"}}, 30, nil)
	require.NoError(t, err)
	rows, err := pg.ListImportRows(ctx, id)
	require.NoError(t, err)
	assert.Len(t, rows, 2)

	// Linhas com seq repetido: a gravação falha e nem a execução fica.
	_, err = db.RecordImportRun(ctx, run, []store.InsertImportRowsParams{row, row}, 30, nil)
	require.Error(t, err)
	runs, err := pg.ListImportRuns(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, runs, 1, "execução sem as linhas não é gravada")
}

func TestImportReportGeraCSVIgualAoGravadoDireto(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	url := storetest.NewDB(t)
	db, closeDB, err := openImportStore(ctx, url)
	require.NoError(t, err)
	defer closeDB()
	_, err = store.Migrate(ctx, db.(pgImportStore).pool)
	require.NoError(t, err)

	res := &importer.Result{Rows: []importer.Row{
		{Sheet: importer.SheetInterfaces, Object: "SW-01|ge1", Field: "descricao", NetBox: "a", Netdisco: "=HYPERLINK(1)", LibreNMS: "b", Chosen: "=HYPERLINK(1)", Reason: "R9", Action: "atualizar"},
		{Sheet: importer.SheetDevices, Object: "SW-01", Field: "serial", NetBox: "", Netdisco: "X1", LibreNMS: "X1", Chosen: "X1", Reason: "R9", Action: "criar"},
		{Sheet: importer.SheetInterfaces, Object: "SW-01|ge2", Field: "mtu", Netdisco: "1500", Chosen: "1500", Reason: "R9", Action: "atualizar"},
		{Sheet: importer.SheetUnresolved, Object: "SW-02", Field: "import_sem_site", Chosen: "sem regra, com, vírgula", Action: "nao_resolvido"},
		// String SNMP preenchida com NUL e UTF-8 inválido: o PostgreSQL recusa
		// os dois num campo text.
		{Sheet: importer.SheetInterfaces, Object: "SW-01|ge3", Field: "descricao", Netdisco: "uplink\x00\x00", LibreNMS: "porta \xff", Chosen: "uplink\x00", Reason: "R9", Action: "atualizar"},
	}}
	direto := t.TempDir()
	_, err = importer.WriteCSV(direto, res)
	require.NoError(t, err)
	id, err := recordRun(ctx, db, importRun{startedAt: time.Now(), mode: "dry-run", res: res, keep: 30, trigger: triggerImport})
	require.NoError(t, err)

	dir := t.TempDir()
	cfgPath, secPath := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml")
	// A configuração recusa senha na URL (R10): a do contêiner de teste vai
	// por PGPASSWORD.
	u, err := neturl.Parse(url)
	require.NoError(t, err)
	if pass, ok := u.User.Password(); ok {
		t.Setenv("PGPASSWORD", pass)
		u.User = neturl.User(u.User.Username())
	}
	cfg := "env: local\ndatabase_url: \"" + u.String() + "\"\n" +
		"netbox: { url: \"http://127.0.0.1:1\", service_username: palantir }\n" +
		"netdisco: { url: \"http://127.0.0.1:1\" }\nlibrenms: { url: \"http://127.0.0.1:1\" }\n" +
		"import:\n  output_dir: \"" + filepath.Join(dir, "import") + "\"\n"
	sec := "netbox_token: \"nbt_x.y\"\nnetbox_webhook_secret: \"x\"\nnetdisco_token: \"x\"\nlibrenms_token: \"x\"\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))
	require.NoError(t, os.WriteFile(secPath, []byte(sec), 0o600))

	code, stdout, stderr := runArgs(t, "import", "report", "--config", cfgPath, "--secrets", secPath)
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, fmt.Sprintf("Execução #%d (import, dry-run, all)", id), "sem --run, a mais recente")
	assert.Contains(t, stdout, "5 linhas")
	doBanco := filepath.Join(dir, "import", fmt.Sprintf("execucao-%d", id))
	for _, s := range importer.Sheets {
		a, err := os.ReadFile(filepath.Join(direto, s+".csv"))
		require.NoError(t, err)
		b, err := os.ReadFile(filepath.Join(doBanco, s+".csv"))
		require.NoError(t, err)
		assert.Equal(t, string(a), string(b), "planilha %s igual byte a byte", s)
	}

	code, _, stderr = runArgs(t, "import", "report", "--config", cfgPath, "--secrets", secPath, "--run", "999")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "execução #999 não existe")
}

func TestRetencaoFicaComAsUltimasExecucoes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, closeDB, err := openImportStore(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	defer closeDB()
	pg := db.(pgImportStore)
	_, err = store.Migrate(ctx, pg.pool)
	require.NoError(t, err)

	res := &importer.Result{Rows: []importer.Row{{Sheet: importer.SheetDevices, Object: "SW-01", Field: "serial"}}}
	var last int64
	for range 5 {
		last, err = recordRun(ctx, db, importRun{startedAt: time.Now(), mode: "dry-run", res: res, keep: 3})
		require.NoError(t, err)
	}
	runs, err := pg.ListImportRuns(ctx, 10)
	require.NoError(t, err)
	require.Len(t, runs, 3, "import.retention_runs")
	assert.Equal(t, last, runs[0].ID)
}

func TestTravaDosCiclosUmPorVez(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, closeDB, err := openImportStore(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	defer closeDB()

	release, ok, err := db.TryCycleLock(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok2, err := db.TryCycleLock(ctx)
	require.NoError(t, err)
	assert.False(t, ok2, "um import e um reconcile nunca rodam juntos")
	release()
	release3, ok3, err := db.TryCycleLock(ctx)
	require.NoError(t, err)
	assert.True(t, ok3, "solta ao terminar")
	release3()
}

func TestR3_ReconcileRepetidoNaoGravaAsLinhasDeNovo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, closeDB, err := openImportStore(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	defer closeDB()
	pg := db.(pgImportStore)
	_, err = store.Migrate(ctx, pg.pool)
	require.NoError(t, err)

	res := &importer.Result{Rows: []importer.Row{{Sheet: importer.SheetDevices, Object: "SW-01", Field: "serial", Chosen: "X1"}}}
	run := func(trigger string, r *importer.Result) int64 {
		t.Helper()
		id, err := recordRun(ctx, db, importRun{startedAt: time.Now(), mode: "dry-run", res: r, keep: 30, trigger: trigger, dedupe: automaticTriggers})
		require.NoError(t, err)
		return id
	}
	a := run(triggerReconcileScheduled, res)
	b := run(triggerReconcileEvent, res)
	rb, err := pg.GetImportRun(ctx, b)
	require.NoError(t, err)
	require.NotNil(t, rb.RowsFrom, "a mesma execução repetida aponta para a que tem as linhas")
	assert.Equal(t, a, *rb.RowsFrom)
	var n int
	require.NoError(t, pg.pool.QueryRow(ctx, `SELECT count(*) FROM import_rows`).Scan(&n))
	assert.Equal(t, 1, n, "as linhas não são gravadas de novo")

	mudou := &importer.Result{Rows: []importer.Row{{Sheet: importer.SheetDevices, Object: "SW-01", Field: "serial", Chosen: "X2"}}}
	c := run(triggerReconcileScheduled, mudou)
	rc, err := pg.GetImportRun(ctx, c)
	require.NoError(t, err)
	assert.Nil(t, rc.RowsFrom, "linhas diferentes são gravadas")
}

func TestRetencaoPorGatilhoNaoApagaImportNemLinhasEmUso(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, closeDB, err := openImportStore(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	defer closeDB()
	pg := db.(pgImportStore)
	_, err = store.Migrate(ctx, pg.pool)
	require.NoError(t, err)

	res := &importer.Result{Rows: []importer.Row{{Sheet: importer.SheetDevices, Object: "SW-01", Field: "serial"}}}
	manual, err := recordRun(ctx, db, importRun{startedAt: time.Now(), mode: "apply", res: res, keep: 2, trigger: triggerImport})
	require.NoError(t, err)
	var first, last int64
	for i := range 5 {
		id, err := recordRun(ctx, db, importRun{startedAt: time.Now(), mode: "dry-run", res: res, keep: 2, trigger: triggerReconcileScheduled, dedupe: automaticTriggers})
		require.NoError(t, err)
		if i == 0 {
			first = id
		}
		last = id
	}
	_, err = pg.GetImportRun(ctx, manual)
	require.NoError(t, err, "o import manual não sai pela retenção do reconcile")
	_, err = pg.GetImportRun(ctx, last)
	require.NoError(t, err)
	_, err = pg.GetImportRun(ctx, first)
	require.NoError(t, err, "a execução que guarda as linhas das que ficaram não é apagada")
	runs, err := pg.ListImportRuns(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, runs, 4, "import + 2 últimas do reconcile + a que guarda as linhas delas")
}

func TestR12_VarreduraAutomaticaPulaExcecaoETentativaAgendada(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, closeDB, err := openImportStore(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	defer closeDB()
	pg := db.(pgImportStore)
	_, err = store.Migrate(ctx, pg.pool)
	require.NoError(t, err)
	exec := func(sql string) {
		t.Helper()
		_, err := pg.pool.Exec(ctx, sql)
		require.NoError(t, err)
	}
	// 1: pendência aberta (o provision_retry decide quando); 2: exceção;
	// 3: resolvida; 4: tentativa agendada para daqui a 1 h; 5: tentativa
	// vencida; 6: provisionado.
	exec(`INSERT INTO pending_items (kind, object_key, source, status) VALUES
		('provision_blocked', 'netbox-device:1', 'provision', 'open'),
		('provision_failed', 'netbox-device:2', 'provision', 'exception'),
		('provision_blocked', 'netbox-device:3', 'provision', 'resolved'),
		('import_vizinho_desconhecido', 'netbox-device:7', 'import', 'exception')`)
	exec(`INSERT INTO device_inventory (netbox_id, name, state, next_attempt_at) VALUES
		(4, 'D4', 'aguardando', now() + interval '1 hour'),
		(5, 'D5', 'falhou', now() - interval '1 minute'),
		(6, 'D6', 'provisionado', NULL)`)
	skip, err := provisionSkips(pg.Queries)(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int32{2, 4}, skip)

	// O provision_retry pega a vencida, sem a de exceção, e a tira da agenda.
	exec(`INSERT INTO device_inventory (netbox_id, name, state, next_attempt_at) VALUES
		(2, 'D2', 'falhou', now() - interval '1 minute')`)
	due, err := pg.TakeDueInventoryRetries(ctx, store.TakeDueInventoryRetriesParams{Kinds: provisionPendingKinds, MaxRows: 10})
	require.NoError(t, err)
	assert.Equal(t, []int32{5}, due)
	due, err = pg.TakeDueInventoryRetries(ctx, store.TakeDueInventoryRetriesParams{Kinds: provisionPendingKinds, MaxRows: 10})
	require.NoError(t, err)
	assert.Empty(t, due, "tirada da agenda")
}
