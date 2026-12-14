package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// reportStore é o que o import report lê do banco do Palantir (ADR 0007).
type reportStore interface {
	GetImportRun(ctx context.Context, id int64) (store.ImportRun, error)
	ListImportRuns(ctx context.Context, maxRuns int32) ([]store.ImportRun, error)
	ListImportRows(ctx context.Context, runID int64) ([]store.ImportRow, error)
	LatestImportRunByTrigger(ctx context.Context, triggers []string) (store.ImportRun, error)
}

// openReportStore abre o banco para o import report; substituída nos testes.
var openReportStore = func(ctx context.Context, databaseURL string) (reportStore, func(), error) {
	pool, err := store.Connect(ctx, databaseURL)
	if err != nil {
		return nil, nil, err
	}
	return store.New(pool), pool.Close, nil
}

// runImportReport gera de novo as planilhas CSV de uma execução gravada no
// banco (palantir import report), iguais às gravadas na execução. Só lê o
// banco do Palantir: não chama NetBox, Netdisco nem LibreNMS.
func runImportReport(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("import report", stdout)
	var cf configFlags
	cf.register(fs)
	run := fs.Int64("run", 0, "número da execução (padrão: a mais recente do import ou do reconcile manual)")
	out := fs.String("out", "", "diretório das planilhas CSV (padrão: import.output_dir/execucao-<N>)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *run < 0 {
		return usageError{fmt.Errorf("--run %d inválido", *run)}
	}
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	db, closeDB, err := openReportStore(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("abrir o banco: %w", err)
	}
	defer closeDB()

	r, err := findRun(ctx, db, *run)
	if err != nil {
		return err
	}
	// Uma execução automática igual a uma anterior aponta para a que guarda
	// as linhas (migração 00007).
	rowsRun := r.ID
	if r.RowsFrom != nil {
		rowsRun = *r.RowsFrom
	}
	rows, err := db.ListImportRows(ctx, rowsRun)
	if err != nil {
		return fmt.Errorf("ler as linhas da execução #%d: %w", r.ID, err)
	}
	res := &importer.Result{Rows: make([]importer.Row, 0, len(rows))}
	for _, x := range rows {
		res.Rows = append(res.Rows, importer.Row{Sheet: x.Sheet, Object: x.Object, Field: x.Field, NetBox: x.Netbox,
			Netdisco: x.Netdisco, LibreNMS: x.Librenms, Chosen: x.Chosen, Reason: x.Rule, Action: x.Action})
	}
	dir := *out
	if dir == "" {
		dir = filepath.Join(cfg.Import.OutputDir, fmt.Sprintf("execucao-%d", r.ID))
	}
	files, err := importer.WriteCSV(dir, res)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Execução #%d (%s, %s, %s), de %s: %d linhas\n", r.ID, r.Trigger, r.Mode, r.Scope,
		r.StartedAt.Time.UTC().Format(time.RFC3339), len(rows))
	fmt.Fprintf(stdout, "Planilhas: %s (%d arquivos)\n", dir, len(files))
	return nil
}

// findRun acha a execução pedida ou, com id 0, a mais recente do import ou
// do reconcile manual: o reconcile agendado roda a cada poucos minutos e
// esconderia a execução que o operador acabou de rodar. Sem nenhuma
// manual, a mais recente de qualquer gatilho.
func findRun(ctx context.Context, db reportStore, id int64) (store.ImportRun, error) {
	if id > 0 {
		r, err := db.GetImportRun(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return r, fmt.Errorf("execução #%d não existe (a retenção pode tê-la apagado)", id)
		}
		if err != nil {
			return r, fmt.Errorf("ler a execução #%d: %w", id, err)
		}
		return r, nil
	}
	r, err := db.LatestImportRunByTrigger(ctx, []string{triggerImport, triggerReconcileManual})
	if err == nil {
		return r, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return r, fmt.Errorf("ler as execuções: %w", err)
	}
	runs, err := db.ListImportRuns(ctx, 1)
	if err != nil {
		return store.ImportRun{}, fmt.Errorf("ler as execuções: %w", err)
	}
	if len(runs) == 0 {
		return store.ImportRun{}, errors.New("nenhuma execução registrada: rode palantir import primeiro")
	}
	return runs[0], nil
}
