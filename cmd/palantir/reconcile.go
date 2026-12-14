package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// runReconcile roda um ciclo de reconcile sob demanda (M4.1): o mesmo
// ciclo da importação (observado x NetBox, mudanças automáticas pela R5,
// pendências e execução registrada), no modo modes.reconcile. O serve roda
// o mesmo ciclo a cada schedules.reconcile e depois de eventos do NetBox.
func runReconcile(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("reconcile", stdout)
	var cf configFlags
	cf.register(fs)
	apply := fs.Bool("apply", false, "grava no NetBox (padrão: modes.reconcile da configuração, dry-run se ausente)")
	dryRun := fs.Bool("dry-run", false, "força a simulação, mesmo com modes.reconcile: apply")
	timeout := fs.Duration("timeout", 30*time.Minute, "prazo do ciclo")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return usageError{fmt.Errorf("--timeout %s inválido: deve ser maior que zero", *timeout)}
	}
	if *apply && *dryRun {
		return usageError{errors.New("--apply e --dry-run juntos: escolha um")}
	}
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	// Gravar exige --apply ou modes.reconcile: apply (R2, ADR 0004).
	mode := cfg.Modes.Reconcile
	switch {
	case *dryRun:
		mode = model.DryRun
	case *apply:
		mode = model.Apply
	}
	log := newLogger(os.Stderr, cfg.Env).With("component", "reconcile", "mode", string(mode))
	clients, err := newSourceClients(cfg, log, roleCLI)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	startedAt := time.Now()

	db, closeDB, openErr, err := openCycleDB(ctx, cfg, mode, log)
	if err != nil {
		return err
	}
	defer closeDB()

	r, cycleErr := importCycle(ctx, cfg, log, clients, db, cycleOpts{mode: mode, startedAt: startedAt, trigger: triggerReconcileManual, waitLock: manualLockWait})
	if r == nil {
		return errors.Join(openErr, cycleErr)
	}
	if err := printImport(stdout, "Reconcile", r.mode, r.dir, r.files, r.res, r.applied, r.failed); err != nil {
		return err
	}
	if r.runID > 0 {
		fmt.Fprintf(stdout, "Execução registrada: #%d\n", r.runID)
	}
	return errors.Join(openErr, cycleErr)
}
