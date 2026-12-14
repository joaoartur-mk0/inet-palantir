package confstore_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func chave(t *testing.T) *secretbox.Key {
	t.Helper()
	h, err := secretbox.Generate()
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "master.key")
	require.NoError(t, secretbox.WriteFile(p, h))
	k, err := secretbox.LoadFile(p)
	require.NoError(t, err)
	return k
}

// dumpSecrets devolve tudo o que as tabelas de segredos guardam, em bytes.
func dumpSecrets(ctx context.Context, t *testing.T, pool *pgxpool.Pool) []byte {
	t.Helper()
	var b []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(string_agg(name || key_id || encode(nonce, 'escape') || encode(ciphertext, 'escape') || updated_by, ''), '')::bytea FROM secrets`).Scan(&b))
	var h string
	require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(string_agg(name || action || key_id || changed_by, ''), '') FROM secrets_history`).Scan(&h))
	return append(b, h...)
}

func carregarSegredos(ctx context.Context, t *testing.T, sec confstore.Secrets, file string, log *slog.Logger) *config.Config {
	t.Helper()
	cfg := config.Defaults()
	require.NoError(t, confstore.LoadSecrets(ctx, sec, &cfg, file, log))
	return &cfg
}

func TestR10_SegredoNoBancoSempreCifrado(t *testing.T) {
	ctx, pool := novoBanco(t)
	sec := confstore.Secrets{Pool: pool, Key: chave(t)}
	_, file := arquivos(t, configBase, segredosBase)
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))

	// Primeira carga: importa o arquivo, cifrado.
	cfg := carregarSegredos(ctx, t, sec, file, log)
	assert.Equal(t, sentinela+"-nb", cfg.Secrets.NetBoxToken.Reveal())
	assert.Equal(t, sentinela+"-snmp", cfg.Secrets.CredentialProfiles["padrao-rb"].SNMP.Community.Reveal())
	assert.Contains(t, logs.String(), "segredos importados")
	assert.NotContains(t, logs.String(), sentinela)

	dump := dumpSecrets(ctx, t, pool)
	assert.NotEmpty(t, dump)
	assert.False(t, bytes.Contains(dump, []byte(sentinela)), "nenhum valor em claro no banco")

	// Depois, vale o banco: o arquivo mudado não é lido.
	require.NoError(t, os.WriteFile(file, []byte("netbox_token: outro\n"), 0o600))
	logs.Reset()
	cfg = carregarSegredos(ctx, t, sec, file, log)
	assert.Equal(t, sentinela+"-nb", cfg.Secrets.NetBoxToken.Reveal())
	assert.Contains(t, logs.String(), "secrets.yaml não é mais lido")

	// Sem banco e sem arquivo: erro claro.
	ctx2, pool2 := novoBanco(t)
	err := confstore.LoadSecrets(ctx2, confstore.Secrets{Pool: pool2, Key: sec.Key}, &config.Config{}, filepath.Join(t.TempDir(), "nao-existe.yaml"), log)
	require.ErrorIs(t, err, confstore.ErrNoSecrets)
}

func TestR10_ChaveErradaNaoCarrega(t *testing.T) {
	ctx, pool := novoBanco(t)
	sec := confstore.Secrets{Pool: pool, Key: chave(t)}
	_, err := sec.Save(ctx, []byte(segredosBase), "chefe")
	require.NoError(t, err)

	outra := confstore.Secrets{Pool: pool, Key: chave(t)}
	_, err = outra.Document(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), sec.Key.ID(), "diz com que chave foi cifrado")
	assert.NotContains(t, err.Error(), sentinela)

	// Um valor copiado para outra linha não abre (nome autenticado).
	_, err = pool.Exec(ctx, `UPDATE secrets SET nonce = o.nonce, ciphertext = o.ciphertext
		FROM secrets o WHERE secrets.name = 'netbox_token' AND o.name = 'librenms_token'`)
	require.NoError(t, err)
	_, err = sec.Document(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "netbox_token")
}

func TestR3_GravaSoOQueMudouEApagaOQueSaiu(t *testing.T) {
	ctx, pool := novoBanco(t)
	sec := confstore.Secrets{Pool: pool, Key: chave(t)}
	changed, err := sec.Save(ctx, []byte(segredosBase), "chefe")
	require.NoError(t, err)
	assert.Len(t, changed, 5)

	changed, err = sec.Save(ctx, []byte(segredosBase), "chefe")
	require.NoError(t, err)
	assert.Empty(t, changed, "gravar o mesmo documento não muda nada")

	doc, err := sec.Document(ctx)
	require.NoError(t, err)
	changed, err = sec.Save(ctx, doc, "chefe")
	require.NoError(t, err)
	assert.Empty(t, changed, "o documento remontado é igual ao gravado")

	next := []byte("netbox_token: \"novo\"\nnetbox_webhook_secret: \"" + sentinela + "-wh\"\n")
	changed, err = sec.Save(ctx, next, "outro")
	require.NoError(t, err)
	assert.Equal(t, []string{"netbox_token", "credential_profiles", "librenms_token", "netdisco_token"}, changed)

	hist, err := sec.History(ctx, 50)
	require.NoError(t, err)
	assert.Len(t, hist, 9)
	assert.Equal(t, "outro", hist[0].ChangedBy)
	rows, err := store.New(pool).ListSecrets(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 2)
}

func TestR10_RotacaoRecifraTudo(t *testing.T) {
	ctx, pool := novoBanco(t)
	old := chave(t)
	sec := confstore.Secrets{Pool: pool, Key: old}
	_, err := sec.Save(ctx, []byte(segredosBase), "chefe")
	require.NoError(t, err)
	before, err := sec.Document(ctx)
	require.NoError(t, err)

	next := chave(t)
	n, err := sec.Rotate(ctx, next, "chefe")
	require.NoError(t, err)
	assert.Equal(t, 5, n)

	_, err = sec.Document(ctx)
	require.Error(t, err, "a chave antiga não abre mais")
	after, err := confstore.Secrets{Pool: pool, Key: next}.Document(ctx)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	assert.False(t, bytes.Contains(dumpSecrets(ctx, t, pool), []byte(sentinela)))

	// Rotação com a chave errada não muda nada.
	_, err = sec.Rotate(ctx, chave(t), "chefe")
	require.Error(t, err)
	again, err := confstore.Secrets{Pool: pool, Key: next}.Document(ctx)
	require.NoError(t, err)
	assert.Equal(t, string(after), string(again))
}

func TestAncoraEntreChavesSobreviveAoBanco(t *testing.T) {
	ctx, pool := novoBanco(t)
	sec := confstore.Secrets{Pool: pool, Key: chave(t)}
	doc := "netbox_token: &tok \"" + sentinela + "-nb\"\n" +
		"netdisco_token: *tok\n" +
		"credential_profiles:\n  base:\n    snmp: &snmp {version: v2c, community: \"" + sentinela + "-c\"}\n" +
		"  outro:\n    snmp: *snmp\n"
	_, err := sec.Save(ctx, []byte(doc), "chefe")
	require.NoError(t, err)
	got, err := sec.Document(ctx)
	require.NoError(t, err, "cada linha do banco se basta, sem âncora de outra chave")
	cfg := config.Defaults()
	require.NoError(t, cfg.SetSecretsYAML(got, "teste"))
	assert.Equal(t, sentinela+"-nb", cfg.Secrets.NetdiscoToken.Reveal())
	assert.Equal(t, sentinela+"-c", cfg.Secrets.CredentialProfiles["outro"].SNMP.Community.Reveal())
}
