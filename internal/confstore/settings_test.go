package confstore_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

const configBase = `
env: local
config_storage: database
database_url: "postgres://palantir@localhost/palantir"
netbox: { url: "http://netbox:8080", service_username: palantir }
netdisco: { url: "http://fakes:9000" }
librenms: { url: "http://fakes:9001" }
`

// sentinela é o valor de segredo procurado nas tabelas (R10).
const sentinela = "s3gr3d0-que-nao-pode-vazar"

const segredosBase = `
netbox_token: "` + sentinela + `-nb"
netbox_webhook_secret: "` + sentinela + `-wh"
netdisco_token: "` + sentinela + `-nd"
librenms_token: "` + sentinela + `-lnms"
credential_profiles:
  padrao-rb:
    snmp: { version: v2c, community: "` + sentinela + `-snmp" }
`

func novoBanco(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := store.Connect(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = store.Migrate(ctx, pool)
	require.NoError(t, err)
	return ctx, pool
}

func arquivos(t *testing.T, cfg, secrets string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	c := filepath.Join(dir, "config.yaml")
	s := filepath.Join(dir, "secrets.yaml")
	require.NoError(t, os.WriteFile(c, []byte(cfg), 0o600))
	require.NoError(t, os.WriteFile(s, []byte(secrets), 0o600))
	return c, s
}

func carregar(ctx context.Context, t *testing.T, pool *pgxpool.Pool, cfgText string, log *slog.Logger) *config.Config {
	t.Helper()
	c, s := arquivos(t, cfgText, segredosBase)
	cfg, keys, err := config.LoadFiles(c, s)
	require.NoError(t, err)
	require.NoError(t, confstore.LoadSettings(ctx, pool, cfg, keys, log))
	require.NoError(t, cfg.Validate())
	return cfg
}

func TestR3_SemeaduraIdempotenteEBancoVence(t *testing.T) {
	ctx, pool := novoBanco(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))

	cfg := carregar(ctx, t, pool, configBase+"modes: { import: apply }\nschedules: { reconcile: 5m }\n", log)
	assert.Equal(t, model.Apply, cfg.Modes.Import)
	assert.Equal(t, 5*time.Minute, cfg.Schedules.Reconcile)

	q := store.New(pool)
	rows, err := q.ListSettings(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2, "só os grupos que o arquivo define são semeados")
	assert.Equal(t, confstore.SeedUser, rows[0].UpdatedBy)

	// Subir de novo não duplica nem troca nada (R3).
	_ = carregar(ctx, t, pool, configBase+"modes: { import: apply }\nschedules: { reconcile: 5m }\n", log)
	hist, err := confstore.History(ctx, q, 50)
	require.NoError(t, err)
	assert.Len(t, hist, 2)
	assert.Empty(t, logs.String(), "arquivo igual ao banco não gera aviso")

	// Depois de semeado, o banco vence o arquivo e o log avisa.
	cfg = carregar(ctx, t, pool, configBase+"modes: { import: dry-run }\n", log)
	assert.Equal(t, model.Apply, cfg.Modes.Import, "vale o do banco")
	assert.Contains(t, logs.String(), "grupo do config.yaml ignorado")
}

func TestR2_ModoGravadoValeNaProximaCarga(t *testing.T) {
	ctx, pool := novoBanco(t)
	log := slog.New(slog.DiscardHandler)
	cfg := carregar(ctx, t, pool, configBase, log)
	assert.Equal(t, model.DryRun, cfg.Modes.Provision)

	next, err := confstore.SaveSetting(ctx, pool, cfg, "modes", "provision: apply\nreconcile: apply\n", "chefe")
	require.NoError(t, err)
	assert.Equal(t, model.Apply, next.Modes.Provision)
	assert.Equal(t, model.DryRun, cfg.Modes.Provision, "a configuração vigente não muda por baixo do ciclo em andamento")

	again := carregar(ctx, t, pool, configBase, log)
	assert.Equal(t, model.Apply, again.Modes.Provision)
	assert.Equal(t, model.Apply, again.Modes.Reconcile)
	assert.Equal(t, model.DryRun, again.Modes.Import, "campo ausente volta ao padrão seguro")

	hist, err := confstore.History(ctx, store.New(pool), 10)
	require.NoError(t, err)
	require.NotEmpty(t, hist)
	assert.Equal(t, "chefe", hist[0].ChangedBy)
}

func TestValorInvalidoNaoEGravado(t *testing.T) {
	ctx, pool := novoBanco(t)
	cfg := carregar(ctx, t, pool, configBase, slog.New(slog.DiscardHandler))

	for name, c := range map[string][2]string{
		"modo inválido":       {"modes", "provision: talvez\n"},
		"campo desconhecido":  {"modes", "provisao: apply\n"},
		"intervalo sem pausa": {"schedules", "reconcile: 1s\n"},
		"grupo do arquivo":    {"collectors", "enabled: true\n"},
	} {
		_, err := confstore.SaveSetting(ctx, pool, cfg, c[0], c[1], "chefe")
		require.Error(t, err, name)
		assert.True(t, errors.Is(err, confstore.ErrInvalid), name)
	}
	rows, err := store.New(pool).ListSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestR10_ConfigNoBancoSemSegredo(t *testing.T) {
	ctx, pool := novoBanco(t)
	cfg := carregar(ctx, t, pool, configBase+"modes: { import: apply }\ntelegram: { mode: log, chat_id: \"-1\" }\n", slog.New(slog.DiscardHandler))
	for _, k := range config.SettingKeys() {
		_, err := confstore.SaveSetting(ctx, pool, cfg, k, must(cfg.SettingYAML(k)), "chefe")
		require.NoError(t, err, k)
	}
	var dump string
	require.NoError(t, pool.QueryRow(ctx, "SELECT coalesce(string_agg(value, ''), '') FROM settings_history").Scan(&dump))
	assert.NotContains(t, dump, sentinela)
}

func must(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}
