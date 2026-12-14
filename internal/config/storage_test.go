package config

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestSettingYAMLIdaEVolta(t *testing.T) {
	cfg, err := carregar(t, configMinima+`
modes: { import: apply, reconcile: apply }
schedules: { reconcile: 5m }
import:
  sites:
    - { site: centro, name: "^RB-CENTRO" }
vlanpath:
  origins:
    - { vlan: 100, device: RB-CENTRO-01, kind: pppoe }
`, segredosMinimos)
	require.NoError(t, err)
	for _, key := range SettingKeys() {
		text, err := cfg.SettingYAML(key)
		require.NoError(t, err, key)
		other := Defaults()
		require.NoError(t, other.ApplySetting(key, text), key)
		again, err := other.SettingYAML(key)
		require.NoError(t, err)
		assert.Equal(t, text, again, key)
	}
	text, err := cfg.SettingYAML("schedules")
	require.NoError(t, err)
	assert.Contains(t, text, "reconcile: 5m0s", "duração legível no banco")
}

func TestApplySettingVoltaAoPadraoECampoDesconhecidoEErro(t *testing.T) {
	cfg := Defaults()
	cfg.Modes.Import = model.Apply
	cfg.Modes.Reconcile = model.Apply
	require.NoError(t, cfg.ApplySetting("modes", "provision: apply\n"))
	assert.Equal(t, model.DryRun, cfg.Modes.Import, "campo ausente volta ao padrão, não ao do arquivo")
	assert.Equal(t, model.Apply, cfg.Modes.Provision)

	err := cfg.ApplySetting("modes", "provisao: apply\n")
	require.Error(t, err, "erro de digitação não pode desligar uma proteção em silêncio")
	require.Error(t, cfg.ApplySetting("database_url", "x"), "só os grupos do banco")
	require.Error(t, cfg.ApplySetting("collectors", "enabled: true\n"), "coleta direta só pelo arquivo (R13)")
}

func TestLoadFilesInformaOsGruposDoArquivo(t *testing.T) {
	dir := t.TempDir()
	cfgPath := escrever(t, dir, "config.yaml", configMinima+"config_storage: database\nschedules: { reconcile: 3m }\nmodes: { import: apply }\n", 0o644)
	cfg, keys, err := LoadFiles(cfgPath, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"modes", "schedules"}, keys)
	assert.Equal(t, StorageDatabase, cfg.Storage)
	assert.Equal(t, 3*time.Minute, cfg.Schedules.Reconcile)
	assert.True(t, cfg.Secrets.NetBoxToken.IsZero(), "sem secrets.yaml")
}

func TestConfigStorageInvalido(t *testing.T) {
	_, err := carregar(t, configMinima+"config_storage: banco\n", segredosMinimos)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config_storage")
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, StorageFile, cfg.Storage, "padrão é o arquivo")
}

func TestR10_GruposDoBancoNaoTemSegredo(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	for _, key := range SettingKeys() {
		text, err := cfg.SettingYAML(key)
		require.NoError(t, err)
		assert.NotContains(t, text, sentinela, key)
		for _, s := range SecretKeys() {
			assert.False(t, strings.Contains(text, s+":"), "%s carrega a chave de segredo %s", key, s)
		}
	}
}
