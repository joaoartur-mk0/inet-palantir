package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

const segredoTeste = "nd-valor-novo-sentinela"

func arquivosSecret(t *testing.T) (cfg, sec string) {
	t.Helper()
	dir := t.TempDir()
	cfg, sec = filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("env: local\ndatabase_url: \"postgres://palantir@localhost/palantir\"\n"+
		"netbox: { url: \"http://nb\", service_username: palantir }\nnetdisco: { url: \"http://nd\" }\nlibrenms: { url: \"http://ln\" }\n"), 0o600))
	require.NoError(t, os.WriteFile(sec, []byte("# segredos locais\nnetbox_token: \"nbt_a.b\" # do seed\n"+
		"netbox_webhook_secret: \"w\"\nnetdisco_token: \"antigo\"\nlibrenms_token: \"ln\"\ntelegram_bot_token: \"\"\n"+
		"credential_profiles:\n  padrao-rb:\n    snmp: { version: v2c, community: \"c\" }\n"), 0o600))
	return cfg, sec
}

func TestSecretList(t *testing.T) {
	_, sec := arquivosSecret(t)
	code, out, errOut := runArgs(t, "secret", "list", "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	assert.Regexp(t, `netbox_token\s+definida`, out)
	assert.Regexp(t, `telegram_bot_token\s+vazia`, out)
	assert.Regexp(t, `netdisco_password\s+ausente`, out)
	assert.Regexp(t, `credential_profiles\s+padrao-rb`, out)
	assert.NotContains(t, out, "nbt_a.b", "valor nunca na saída (R10)")
	assert.NotContains(t, out, "antigo")
}

func TestR10_SecretSetNuncaExibeOValor(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	// Sem terminal: lê a primeira linha da entrada padrão.
	withSetupInput(t, segredoTeste+"\n", false)
	code, out, errOut := runArgs(t, "secret", "set", "netdisco_token", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	assert.NotContains(t, out+errOut, segredoTeste)
	assert.Contains(t, out, "netdisco_token gravado")

	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, segredoTeste, loaded.Secrets.NetdiscoToken.Reveal())
	assert.Equal(t, "nbt_a.b", loaded.Secrets.NetBoxToken.Reveal(), "as outras chaves ficam")
	raw, err := os.ReadFile(sec)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "# segredos locais", "comentários ficam")
	assert.Contains(t, string(raw), "# do seed")
	assert.Contains(t, string(raw), "padrao-rb")
	st, err := os.Stat(sec)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	// Terminal: pede sem eco (flags antes da chave).
	withSetupInput(t, "", true)
	code, out, errOut = runArgs(t, "secret", "set", "--config", cfg, "--secrets", sec, "telegram_bot_token")
	require.Equal(t, 0, code, errOut)
	assert.NotContains(t, out, "nbt_tty.segredo")
	loaded, err = config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, "nbt_tty.segredo", loaded.Secrets.TelegramBotToken.Reveal())
}

func TestSecretSetRecusaSemGravar(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	before, err := os.ReadFile(sec)
	require.NoError(t, err)

	withSetupInput(t, "\n", false)
	code, _, errOut := runArgs(t, "secret", "set", "netdisco_token", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "valor vazio")

	withSetupInput(t, "x\n", false)
	code, _, errOut = runArgs(t, "secret", "set", "credential_profiles", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "desconhecida")

	code, _, _ = runArgs(t, "secret", "set", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 2, code)
	code, _, _ = runArgs(t, "secret", "apagar")
	assert.Equal(t, 2, code)
	code, _, _ = runArgs(t, "secret")
	assert.Equal(t, 2, code)
	code, out, _ := runArgs(t, "secret", "--help")
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "netdisco_token")

	// Config inválido: o valor novo não substitui o arquivo.
	require.NoError(t, os.WriteFile(cfg, []byte("env: x\n"), 0o600))
	withSetupInput(t, "novo\n", false)
	code, _, errOut = runArgs(t, "secret", "set", "librenms_token", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "nada foi gravado")
	after, err := os.ReadFile(sec)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	entries, err := os.ReadDir(filepath.Dir(sec))
	require.NoError(t, err)
	assert.Len(t, entries, 2, "temporário removido")

	// Arquivo inexistente ou que não é mapa.
	code, _, errOut = runArgs(t, "secret", "list", "--secrets", filepath.Join(t.TempDir(), "nao-existe.yaml"))
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "palantir setup")
	lista := filepath.Join(t.TempDir(), "s.yaml")
	require.NoError(t, os.WriteFile(lista, []byte("- a\n"), 0o600))
	code, _, errOut = runArgs(t, "secret", "list", "--secrets", lista)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "mapa")
}

func TestSecretSetAcrescentaEEscapa(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	raw, err := os.ReadFile(sec)
	require.NoError(t, err)
	// Sem telegram_bot_token e sem quebra de linha no fim.
	require.NoError(t, os.WriteFile(sec, []byte(strings.Replace(strings.TrimRight(string(raw), "\n"), "telegram_bot_token: \"\"\n", "", 1)), 0o600))
	especial := `a"b\c <d> #e: f`
	withSetupInput(t, especial+"\n", false)
	code, _, errOut := runArgs(t, "secret", "set", "telegram_bot_token", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, especial, loaded.Secrets.TelegramBotToken.Reveal())

	// Valor em várias linhas: não edita.
	require.NoError(t, os.WriteFile(sec, []byte("netbox_token: \"nbt_a.b\"\nnetbox_webhook_secret: \"w\"\nnetdisco_token: \"x\"\nlibrenms_token: |\n  bloco\n"), 0o600))
	withSetupInput(t, "novo\n", false)
	code, _, errOut = runArgs(t, "secret", "set", "librenms_token", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "à mão")
	require.NoError(t, os.WriteFile(sec, []byte("netbox_token: \"nbt_a.b\"\nnetbox_webhook_secret: \"w\"\nnetdisco_token: \"x\nquebrado\"\nlibrenms_token: \"y\"\n"), 0o600))
	withSetupInput(t, "novo\n", false)
	code, _, errOut = runArgs(t, "secret", "set", "netdisco_token", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "à mão")
}

func TestSecretSetMantemOSymlink(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	link := filepath.Join(t.TempDir(), "secrets.yaml")
	require.NoError(t, os.Symlink(sec, link))
	withSetupInput(t, "novo-valor\n", false)
	code, _, errOut := runArgs(t, "secret", "set", "netdisco_token", "--config", cfg, "--secrets", link)
	require.Equal(t, 0, code, errOut)
	st, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotZero(t, st.Mode()&os.ModeSymlink, "o link continua link")
	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, "novo-valor", loaded.Secrets.NetdiscoToken.Reveal(), "o destino recebeu o valor")
}

func TestSecretSetVariasChavesValidaJuntas(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	raw, err := os.ReadFile(cfg)
	require.NoError(t, err)
	login := strings.Replace(string(raw), `netdisco: { url: "http://nd" }`, `netdisco: { url: "http://nd", auth: login }`, 1)
	require.NoError(t, os.WriteFile(cfg, []byte(login), 0o600))

	// Uma de cada vez não passa na validação (falta a outra)...
	withSetupInput(t, "leitura\n", false)
	code, _, errOut := runArgs(t, "secret", "set", "netdisco_username", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "netdisco_password: obrigatório")

	// ...as duas juntas, sim.
	withSetupInput(t, " leitura \nsenha-sentinela\n", false)
	code, out, errOut := runArgs(t, "secret", "set", "netdisco_username", "netdisco_password", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "netdisco_username, netdisco_password gravado")
	assert.NotContains(t, out, "senha-sentinela")
	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, "leitura", loaded.Secrets.NetdiscoUsername.Reveal(), "sem espaços nas pontas")
	assert.Equal(t, "senha-sentinela", loaded.Secrets.NetdiscoPassword.Reveal())

	code, _, _ = runArgs(t, "secret", "set", "librenms_token", "librenms_token", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 2, code)
}

func TestSecretFlagsAntesDaAcaoEValorComoDigitado(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	code, out, errOut := runArgs(t, "secret", "--secrets", sec, "list")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "netbox_token")

	// Senha como digitada; token sem os espaços das pontas.
	withSetupInput(t, " com espaços \r\n tok \n", false)
	code, _, errOut = runArgs(t, "secret", "--config", cfg, "--secrets", sec, "set", "netdisco_password", "netdisco_token")
	require.Equal(t, 0, code, errOut)
	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, " com espaços ", loaded.Secrets.NetdiscoPassword.Reveal(), "só a quebra de linha sai")
	assert.Equal(t, "tok", loaded.Secrets.NetdiscoToken.Reveal())

	// Depois de "--", tudo é chave.
	code, _, errOut = runArgs(t, "secret", "set", "--config", cfg, "--secrets", sec, "--", "--secrets")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, `chave "--secrets" desconhecida`)

	withSetupInput(t, "   \n", false)
	code, _, errOut = runArgs(t, "secret", "set", "netdisco_token", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "valor vazio")
	code, out, _ = runArgs(t, "secret", "help")
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "netdisco_username e netdisco_password")
}

func TestRemoveSecretText(t *testing.T) {
	raw := []byte("# topo\nnetdisco_token: \"x\" # c\nnetdisco_password: \"p\"\n")
	out, err := removeSecretText(raw, "netdisco_password")
	require.NoError(t, err)
	assert.Equal(t, "# topo\nnetdisco_token: \"x\" # c\n", string(out))
	same, err := removeSecretText(out, "nao_existe")
	require.NoError(t, err)
	assert.Equal(t, out, same)
	_, err = removeSecretText([]byte("netdisco_password: |\n  bloco\n"), "netdisco_password")
	require.ErrorContains(t, err, "à mão")
}

func TestSecretSetSemConfigNaoCulpaOValor(t *testing.T) {
	_, sec := arquivosSecret(t)
	withSetupInput(t, "x\n", false)
	code, _, errOut := runArgs(t, "secret", "set", "librenms_token", "--secrets", sec, "--config", filepath.Join(t.TempDir(), "nao-existe.yaml"))
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "informe --config")
}
