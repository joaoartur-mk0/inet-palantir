package main

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
)

func TestR2_ReconcileDryRunNaoChamaNetBox(t *testing.T) {
	env := ambienteImport(t, false)
	code, stdout, stderr := runArgs(t, "reconcile", "--config", env.cfg, "--secrets", env.sec)
	require.Equal(t, 0, code, stderr)
	assert.Empty(t, *env.writes, "modes.reconcile é dry-run por padrão (ADR 0004)")
	assert.Contains(t, stdout, "Reconcile (dry-run)")
	assert.Contains(t, stdout, "Execução registrada: #1")
	require.Len(t, env.db.runs, 1)
	assert.Equal(t, "reconcile-manual", env.db.runs[0].Trigger)
	assert.Empty(t, env.db.idMap, "dry-run não grava vínculos nem pendências")
}

func TestReconcileModoApplyNaConfiguracaoGrava(t *testing.T) {
	env := ambienteImport(t, true)
	raw, err := os.ReadFile(env.cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(env.cfg, append(raw, []byte("modes:\n  reconcile: apply\n")...), 0o600))
	code, stdout, stderr := runArgs(t, "reconcile", "--config", env.cfg, "--secrets", env.sec)
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Reconcile (apply)")
	assert.NotEmpty(t, *env.writes)
	assert.NotEmpty(t, env.db.idMap)

	// --dry-run sempre simula, mesmo com modes.reconcile: apply.
	*env.writes = nil
	code, stdout, stderr = runArgs(t, "reconcile", "--config", env.cfg, "--secrets", env.sec, "--dry-run")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Reconcile (dry-run)")
	assert.Empty(t, *env.writes)
}

// esperaCurta encurta a espera da trava nos testes.
func esperaCurta(t *testing.T, wait time.Duration) {
	t.Helper()
	pw, pp := manualLockWait, lockPollEvery
	manualLockWait, lockPollEvery = wait, 10*time.Millisecond
	t.Cleanup(func() { manualLockWait, lockPollEvery = pw, pp })
}

func TestReconcileComOutroCicloRodandoNaoComeca(t *testing.T) {
	env := ambienteImport(t, true)
	esperaCurta(t, 50*time.Millisecond)
	env.db.busy = true
	code, _, stderr := runArgs(t, "reconcile", "--config", env.cfg, "--secrets", env.sec, "--apply")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "em andamento")
	assert.Empty(t, *env.writes, "nada vai ao NetBox com outro ciclo rodando")
	assert.Empty(t, env.db.runs)
}

func TestImportEsperaOOutroCicloTerminar(t *testing.T) {
	env := ambienteImport(t, false)
	esperaCurta(t, 5*time.Second)
	env.db.mu.Lock()
	env.db.busy = true
	env.db.mu.Unlock()
	go func() {
		time.Sleep(100 * time.Millisecond)
		env.db.mu.Lock()
		env.db.busy = false // o reconcile agendado terminou
		env.db.mu.Unlock()
	}()
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Greater(t, env.db.tries, 1, "esperou a trava em vez de desistir")
	require.Len(t, env.db.runs, 1)
}

func TestImportRegistraOGatilho(t *testing.T) {
	env := ambienteImport(t, false)
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	require.Len(t, env.db.runs, 1)
	assert.Equal(t, "import", env.db.runs[0].Trigger)
}

func servicoReconcile(t *testing.T, env importEnv) reconcileService {
	t.Helper()
	cfg, err := config.Load(env.cfg, env.sec)
	require.NoError(t, err)
	log := slog.New(slog.DiscardHandler)
	clients, err := newSourceClients(cfg, log, roleServe)
	require.NoError(t, err)
	return reconcileService{cfg: cfg, clients: clients, db: env.db, log: log}
}

func TestReconcileDoServeRegistraOGatilhoSemPlanilhas(t *testing.T) {
	env := ambienteImport(t, false)
	svc := servicoReconcile(t, env)
	require.NoError(t, svc.Reconcile(t.Context(), jobs.ReconcileScheduled))
	require.Len(t, env.db.runs, 1)
	assert.Equal(t, "reconcile-agendado", env.db.runs[0].Trigger)
	assert.Equal(t, "dry-run", env.db.runs[0].Mode, "modes.reconcile")
	assert.NotEmpty(t, env.db.rows[0], "as linhas ficam no banco")
	_, err := os.Stat(svc.cfg.Import.OutputDir)
	assert.True(t, os.IsNotExist(err), "o ciclo agendado não grava planilhas em disco")
	assert.Empty(t, *env.writes)
}

func TestReconcileDoServeComOutroCicloDevolveOcupado(t *testing.T) {
	env := ambienteImport(t, false)
	env.db.busy = true
	err := servicoReconcile(t, env).Reconcile(t.Context(), jobs.ReconcileEvent)
	assert.ErrorIs(t, err, jobs.ErrReconcileBusy, "o job se adia em vez de falhar")
	assert.Empty(t, env.db.runs)
}
