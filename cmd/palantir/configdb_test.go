package main

import (
	"bytes"
	"context"
	"log/slog"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

const sentinelaDB = "s3gr3d0-que-nao-pode-vazar"

// ambienteDB monta config.yaml com config_storage: database, um
// secrets.yaml para a semeadura e o caminho da chave mestra (ainda não
// criada), sobre um banco migrado.
func ambienteDB(t *testing.T) (ctx context.Context, cf configFlags, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	url = storetest.NewDB(t)
	pool, err := store.Connect(ctx, url)
	require.NoError(t, err)
	_, err = store.Migrate(ctx, pool)
	require.NoError(t, err)
	pool.Close()

	u, err := neturl.Parse(url)
	require.NoError(t, err)
	if pass, ok := u.User.Password(); ok {
		t.Setenv("PGPASSWORD", pass) // a configuração recusa senha na URL (R10)
		u.User = neturl.User(u.User.Username())
	}
	dir := t.TempDir()
	cf = configFlags{config: filepath.Join(dir, "config.yaml"), secrets: filepath.Join(dir, "secrets.yaml"), masterKey: filepath.Join(dir, "master.key")}
	cfg := "env: local\nconfig_storage: database\ndatabase_url: \"" + u.String() + "\"\n" +
		"netbox: { url: \"http://127.0.0.1:1\", service_username: palantir }\n" +
		"netdisco: { url: \"http://fakes:9000\" }\nlibrenms: { url: \"http://fakes:9001\" }\n" +
		"modes: { import: apply }\n"
	sec := "netbox_token: \"" + sentinelaDB + "-nb\"\nnetbox_webhook_secret: \"x\"\nnetdisco_token: \"x\"\nlibrenms_token: \"x\"\n" +
		"credential_profiles:\n  padrao-rb:\n    snmp: { version: v2c, community: \"" + sentinelaDB + "-snmp\" }\n"
	require.NoError(t, os.WriteFile(cf.config, []byte(cfg), 0o600))
	require.NoError(t, os.WriteFile(cf.secrets, []byte(sec), 0o600))
	return ctx, cf, url
}

func flagsDB(cf configFlags) []string {
	return []string{"--config", cf.config, "--secrets", cf.secrets, "--master-key", cf.masterKey}
}

func TestR10_SemChaveMestraNaoInicia(t *testing.T) {
	ctx, cf, _ := ambienteDB(t)
	_, err := cf.load(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "secret init-key")

	code, out, errOut := runArgs(t, append([]string{"secret", "init-key"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "Guarde uma cópia")
	code, _, errOut = runArgs(t, append([]string{"secret", "init-key"}, flagsDB(cf)...)...)
	assert.Equal(t, 1, code, "nunca sobrescreve")
	assert.Contains(t, errOut, "já existe")

	require.NoError(t, os.Chmod(cf.masterKey, 0o644))
	_, err = cf.load(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aberta demais")
}

func TestR10_ConfiguracaoESegredosDoBanco(t *testing.T) {
	ctx, cf, url := ambienteDB(t)
	code, _, errOut := runArgs(t, append([]string{"secret", "init-key"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)

	cfg, err := cf.load(ctx)
	require.NoError(t, err)
	assert.Equal(t, model.Apply, cfg.Modes.Import, "semeado do config.yaml")
	assert.Equal(t, sentinelaDB+"-nb", cfg.Secrets.NetBoxToken.Reveal(), "importado do secrets.yaml")

	// Depois da importação, o arquivo pode sumir: vale o banco.
	require.NoError(t, os.Remove(cf.secrets))
	cfg, err = cf.load(ctx)
	require.NoError(t, err)
	assert.Equal(t, sentinelaDB+"-snmp", cfg.Secrets.CredentialProfiles["padrao-rb"].SNMP.Community.Reveal())

	code, out, errOut := runArgs(t, append([]string{"secret", "list"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	assert.Regexp(t, `netbox_token\s+definida`, out)
	assert.Contains(t, out, "padrao-rb")
	assert.NotContains(t, out, sentinelaDB)

	withSetupInput(t, "novo-token-librenms\n", false)
	code, out, errOut = runArgs(t, append([]string{"secret", "set", "librenms_token"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "banco (cifrado")
	cfg, err = cf.load(ctx)
	require.NoError(t, err)
	assert.Equal(t, "novo-token-librenms", cfg.Secrets.LibreNMSToken.Reveal())

	// Com a configuração inválida, nada é gravado.
	good, err := os.ReadFile(cf.config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cf.config, []byte(strings.Replace(string(good), "env: local", "env: x", 1)), 0o600))
	withSetupInput(t, "outro\n", false)
	code, _, errOut = runArgs(t, append([]string{"secret", "set", "librenms_token"}, flagsDB(cf)...)...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "nada foi gravado")
	require.NoError(t, os.WriteFile(cf.config, good, 0o600))
	cfg, err = cf.load(ctx)
	require.NoError(t, err)
	assert.Equal(t, "novo-token-librenms", cfg.Secrets.LibreNMSToken.Reveal())

	// O portal grava pelo mesmo backend, com o autor no histórico.
	b, closeFn, err := cf.backend(ctx)
	require.NoError(t, err)
	defer closeFn()
	fs := &fileSecrets{config: cf.config, secrets: cf.secrets, backend: b}
	require.NoError(t, fs.Set(portal.WithActor(ctx, "chefe"), "netdisco_token", "token-do-portal"))
	defined, err := fs.Defined(ctx)
	require.NoError(t, err)
	assert.True(t, defined["netdisco_token"])
	pool, err := store.Connect(ctx, url)
	require.NoError(t, err)
	defer pool.Close()
	var who string
	require.NoError(t, pool.QueryRow(ctx, "SELECT changed_by FROM secrets_history ORDER BY id DESC LIMIT 1").Scan(&who))
	assert.Equal(t, "chefe", who)
	var raw []byte
	require.NoError(t, pool.QueryRow(ctx, "SELECT string_agg(ciphertext, ''::bytea) FROM secrets").Scan(&raw))
	for _, v := range []string{sentinelaDB, "token-do-portal", "novo-token-librenms"} {
		assert.False(t, bytes.Contains(raw, []byte(v)), "valor em claro no banco: %s", v)
	}

	// Rotação: a chave nova passa a valer e a anterior fica guardada.
	code, out, errOut = runArgs(t, append([]string{"secret", "rotate-key"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "segredos recifrados")
	olds, err := filepath.Glob(cf.masterKey + ".old-*")
	require.NoError(t, err)
	require.Len(t, olds, 1)
	cfg, err = cf.load(ctx)
	require.NoError(t, err)
	assert.Equal(t, "token-do-portal", cfg.Secrets.NetdiscoToken.Reveal())
	_, err = os.Stat(cf.masterKey + ".new")
	assert.True(t, os.IsNotExist(err))

	// A chave anterior não abre mais.
	cf2 := cf
	cf2.masterKey = olds[0]
	_, err = cf2.load(ctx)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "cifrado com a chave"), err.Error())
}

func TestR2_ModoMudadoNoBancoValeNoProximoCiclo(t *testing.T) {
	ctx, cf, url := ambienteDB(t)
	code, _, errOut := runArgs(t, append([]string{"secret", "init-key"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	cfg, err := cf.load(ctx)
	require.NoError(t, err)
	pool, err := store.Connect(ctx, url)
	require.NoError(t, err)
	defer pool.Close()

	var logs bytes.Buffer
	live := newLiveConfig(cfg, pool, slog.New(slog.NewJSONHandler(&logs, nil)))
	prov := liveProvisioner{live: live, base: &provision.Service{Mode: model.DryRun}}
	assert.Equal(t, model.DryRun, prov.svc(ctx).Mode)
	assert.Equal(t, model.DryRun, live.approveMode())

	_, err = confstore.SaveSetting(ctx, pool, cfg, "modes", "import: apply\nprovision: apply\napprove_pending: apply\n", "chefe")
	require.NoError(t, err)
	assert.Equal(t, model.DryRun, live.Current().Modes.Provision, "o ciclo em andamento não muda")
	assert.Equal(t, model.Apply, prov.svc(ctx).Mode, "o próximo job lê o modo novo, sem reiniciar")
	assert.Equal(t, model.Apply, live.approveMode())
	assert.Contains(t, logs.String(), "modos trocados")

	reg := &registry{mode: model.DryRun, modeFn: live.approveMode}
	assert.Equal(t, model.Apply, reg.live().mode)
	dec := &decisions{mode: model.DryRun, modeFn: live.approveMode}
	assert.Equal(t, model.Apply, dec.live().mode)
	assert.Equal(t, model.DryRun, (&registry{mode: model.DryRun}).live().mode, "sem modeFn, o da subida")
}

func TestR11_ReleituraComFalhaMantemAUltimaValida(t *testing.T) {
	ctx, cf, url := ambienteDB(t)
	code, _, errOut := runArgs(t, append([]string{"secret", "init-key"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	cfg, err := cf.load(ctx)
	require.NoError(t, err)
	pool, err := store.Connect(ctx, url)
	require.NoError(t, err)
	var logs bytes.Buffer
	live := newLiveConfig(cfg, pool, slog.New(slog.NewJSONHandler(&logs, nil)))
	before := live.Refresh(ctx)

	// Valor gravado por fora, que a validação recusa: segue a última válida.
	_, err = pool.Exec(ctx, "UPDATE settings SET value = $1 WHERE key = 'modes'", "import: talvez\n")
	require.NoError(t, err)
	assert.Same(t, before, live.Refresh(ctx))
	assert.Contains(t, logs.String(), "segue a última válida")

	// Banco fora: idem.
	pool.Close()
	assert.Same(t, before, live.Refresh(ctx))

	// Com config_storage: file, nada é relido.
	fileCfg := *cfg
	fileCfg.Storage = config.StorageFile
	fl := newLiveConfig(&fileCfg, nil, slog.New(slog.DiscardHandler))
	assert.Same(t, &fileCfg, fl.Refresh(ctx))
}

func TestConfiguracaoGravadaPeloPortalValeNaHora(t *testing.T) {
	ctx, cf, url := ambienteDB(t)
	code, _, errOut := runArgs(t, append([]string{"secret", "init-key"}, flagsDB(cf)...)...)
	require.Equal(t, 0, code, errOut)
	cfg, err := cf.load(ctx)
	require.NoError(t, err)
	pool, err := store.Connect(ctx, url)
	require.NoError(t, err)
	defer pool.Close()
	key, err := secretbox.LoadFile(cf.masterKey)
	require.NoError(t, err)

	live := newLiveConfig(cfg, pool, slog.New(slog.DiscardHandler))
	s := dbSettings{pool: pool, live: live, sec: confstore.Secrets{Pool: pool, Key: key}}
	require.NoError(t, s.Save(ctx, "modes", "import: apply\nprovision: apply\n", "chefe"))
	assert.Equal(t, model.Apply, live.Current().Modes.Provision)

	err = s.Save(ctx, "modes", "import: talvez\n", "chefe")
	require.ErrorIs(t, err, portal.ErrSettingInvalid)
	assert.Equal(t, model.Apply, live.Current().Modes.Provision, "valor recusado não troca nada")

	list, err := s.Settings(ctx)
	require.NoError(t, err)
	var modes portal.Setting
	for _, x := range list {
		if x.Key == "modes" {
			modes = x
		}
	}
	assert.Equal(t, "chefe", modes.UpdatedBy)
	assert.Contains(t, modes.Value, "provision: apply")
	hist, err := s.SettingHistory(ctx, 10)
	require.NoError(t, err)
	require.NotEmpty(t, hist)
	assert.Equal(t, "chefe", hist[0].ChangedBy)
	sh, err := s.SecretHistory(ctx, 10)
	require.NoError(t, err)
	assert.NotEmpty(t, sh, "a semeadura dos segredos entra no histórico")
}
