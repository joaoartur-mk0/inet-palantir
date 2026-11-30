package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestReconcileComOutroCicloRodandoNaoComeca(t *testing.T) {
	env := ambienteImport(t, true)
	env.db.busy = true
	code, _, stderr := runArgs(t, "reconcile", "--config", env.cfg, "--secrets", env.sec, "--apply")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "em andamento")
	assert.Empty(t, *env.writes, "nada vai ao NetBox com outro ciclo rodando")
	assert.Empty(t, env.db.runs)
}

func TestImportRegistraOGatilho(t *testing.T) {
	env := ambienteImport(t, false)
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	require.Len(t, env.db.runs, 1)
	assert.Equal(t, "import", env.db.runs[0].Trigger)
}
