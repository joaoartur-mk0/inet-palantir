package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

func withSetupInput(t *testing.T, input string, tty bool) {
	t.Helper()
	prev := setupIO
	setupIO.in = strings.NewReader(input)
	setupIO.isTTY = func() bool { return tty }
	setupIO.noEchoFn = func(string, io.Writer) (string, error) { return "nbt_tty.segredo", nil }
	t.Cleanup(func() { setupIO = prev })
}

func TestSetupInterativoGeraConfiguracaoValida(t *testing.T) {
	dir := t.TempDir()
	// perfil inválido, depois testes; padrões nas demais; tokens digitados.
	withSetupInput(t, strings.Join([]string{
		"talvez", "testes", "", "", "https://netbox.lab.example", "", "https://netdisco.lab.example", "",
		"https://librenms.lab.example", "", "apply", "nbt_abc.def", "chave-netdisco", "token-librenms",
	}, "\n")+"\n", false)
	code, out, errOut := runArgs(t, "setup", "--dir", dir)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "use producao ou testes")
	assert.Contains(t, out, "perfil testes")

	cfg, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, config.EnvLab, cfg.Env)
	assert.Equal(t, "https://netbox.lab.example", cfg.NetBox.URL)
	assert.Equal(t, "palantir", cfg.NetBox.ServiceUsername)
	assert.Equal(t, "127.0.0.1:8080", cfg.Listen)
	assert.Equal(t, "apply", string(cfg.Modes.Import))
	assert.Equal(t, "nbt_abc.def", cfg.Secrets.NetBoxToken.Reveal())
	assert.Len(t, cfg.Secrets.NetBoxWebhookSecret.Reveal(), 64, "segredo do webhook gerado")

	st, err := os.Stat(filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	raw, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "nbt_abc", "token nunca no config.yaml (R10)")
	assert.NotContains(t, out, "nbt_abc", "token nunca na saída (R10)")

	// Não sobrescreve sem --force.
	code, _, errOut = runArgs(t, "setup", "--dir", dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "--force")
}

func TestSetupNaoInterativoComVariaveis(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_env.x")
	t.Setenv("PALANTIR_NETDISCO_TOKEN", "nd")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	code, _, errOut := runArgs(t, "setup", "--dir", dir, "--non-interactive", "--profile", "producao",
		"--netbox-url", "https://netbox.example", "--netdisco-url", "https://netdisco.example", "--librenms-url", "https://librenms.example")
	require.Equal(t, 0, code, errOut)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, config.EnvProd, cfg.Env)
	assert.Equal(t, "dry-run", string(cfg.Modes.Import), "padrão seguro (R2)")
	assert.Equal(t, "/var/lib/inet-palantir/import", cfg.Import.OutputDir)
}

func TestSetupTokenSemEcoNoTerminal(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, strings.Repeat("\n", 2)+"https://nb.example\n\nhttps://nd.example\n\nhttps://ln.example\n\n\n", true)
	code, out, errOut := runArgs(t, "setup", "--dir", dir, "--profile", "testes")
	require.Equal(t, 0, code, errOut)
	assert.NotContains(t, out, "nbt_tty.segredo")
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "nbt_tty.segredo", cfg.Secrets.LibreNMSToken.Reveal())
}

func TestSetupRecusaEntradaIncompletaEInvalida(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "producao\n", false)
	code, _, errOut := runArgs(t, "setup", "--dir", dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "entrada terminou")

	withSetupInput(t, "", false)
	code, _, errOut = runArgs(t, "setup", "--dir", dir, "--non-interactive")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "URL do NetBox: obrigatório")

	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_x.y")
	t.Setenv("PALANTIR_NETDISCO_TOKEN", "nd")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	code, _, errOut = runArgs(t, "setup", "--dir", dir, "--non-interactive", "--profile", "x",
		"--netbox-url", "https://a", "--netdisco-url", "https://b", "--librenms-url", "https://c")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, `"x" inválido`)

	// URL inválida: o config.Load recusa e nada fica gravado.
	code, _, errOut = runArgs(t, "setup", "--dir", dir, "--non-interactive",
		"--netbox-url", "ftp://a", "--netdisco-url", "https://b", "--librenms-url", "https://c")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "inválida")
	_, err := os.Stat(filepath.Join(dir, "config.yaml"))
	assert.True(t, os.IsNotExist(err))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "temporários removidos")
}

func TestSetupForceMantemSegredos(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_a.b")
	t.Setenv("PALANTIR_NETDISCO_TOKEN", "nd")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	args := []string{"setup", "--dir", dir, "--non-interactive", "--netbox-url", "https://a.example", "--netdisco-url", "https://b.example", "--librenms-url", "https://c.example"}
	code, _, errOut := runArgs(t, args...)
	require.Equal(t, 0, code, errOut)
	first, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)

	// Troca só a URL do NetBox: tokens e segredo do webhook ficam.
	t.Setenv("PALANTIR_NETBOX_TOKEN", "")
	t.Setenv("PALANTIR_NETDISCO_TOKEN", "")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "")
	args[5] = "https://novo.example"
	code, _, errOut = runArgs(t, append(args, "--force")...)
	require.Equal(t, 0, code, errOut)
	second, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "https://novo.example", second.NetBox.URL)
	assert.Equal(t, first.Secrets.NetBoxWebhookSecret.Reveal(), second.Secrets.NetBoxWebhookSecret.Reveal())
	assert.Equal(t, "nbt_a.b", second.Secrets.NetBoxToken.Reveal())

	// Interativo: Enter mantém o token atual.
	withSetupInput(t, strings.Repeat("\n", 20), false)
	code, out, errOut := runArgs(t, "setup", "--dir", dir, "--force", "--profile", "testes", "--netbox-url", "https://x.example",
		"--netdisco-url", "https://y.example", "--librenms-url", "https://z.example")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "Enter mantém o atual")
	third, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "nbt_a.b", third.Secrets.NetBoxToken.Reveal())
}

func TestKeepOwner(t *testing.T) {
	dir := t.TempDir()
	cur, tmp := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	require.NoError(t, os.WriteFile(cur, nil, 0o600))
	require.NoError(t, os.WriteFile(tmp, nil, 0o600))
	require.NoError(t, keepOwner(tmp, cur), "mesmo dono: sem erro")
	require.NoError(t, keepOwner(tmp, filepath.Join(dir, "nao-existe")))
}

func TestSetupNetdiscoComLogin(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_a.b")
	t.Setenv("PALANTIR_NETDISCO_USERNAME", "palantir-leitura")
	t.Setenv("PALANTIR_NETDISCO_PASSWORD", "senha-sentinela")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	args := []string{"setup", "--dir", dir, "--non-interactive", "--netdisco-auth", "login",
		"--netbox-url", "https://a.example", "--netdisco-url", "https://b.example", "--librenms-url", "https://c.example"}
	code, out, errOut := runArgs(t, args...)
	require.Equal(t, 0, code, errOut)
	assert.NotContains(t, out, "senha-sentinela")
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, config.NetdiscoAuthLogin, cfg.Netdisco.Auth)
	assert.Equal(t, "palantir-leitura", cfg.Secrets.NetdiscoUsername.Reveal())
	assert.Equal(t, "senha-sentinela", cfg.Secrets.NetdiscoPassword.Reveal())
	assert.True(t, cfg.Secrets.NetdiscoToken.IsZero())

	// --force sem as variáveis: usuário e senha atuais ficam.
	t.Setenv("PALANTIR_NETDISCO_USERNAME", "")
	t.Setenv("PALANTIR_NETDISCO_PASSWORD", "")
	code, _, errOut = runArgs(t, append(args, "--force")...)
	require.Equal(t, 0, code, errOut)
	cfg, err = config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "palantir-leitura", cfg.Secrets.NetdiscoUsername.Reveal())
	assert.Equal(t, "senha-sentinela", cfg.Secrets.NetdiscoPassword.Reveal())

	// Sem usuário em modo não interativo: erro claro.
	dir2 := t.TempDir()
	args[2] = dir2
	code, _, errOut = runArgs(t, args...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "Usuário de leitura no Netdisco")
}

func TestSetupForceMantemOQueNaoPergunta(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_a.b")
	t.Setenv("PALANTIR_NETDISCO_USERNAME", "leitura")
	t.Setenv("PALANTIR_NETDISCO_PASSWORD", "pw")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	base := []string{"setup", "--dir", dir, "--non-interactive", "--netbox-url", "https://a.example", "--netdisco-url", "https://b.example", "--librenms-url", "https://c.example"}
	code, _, errOut := runArgs(t, append(base, "--netdisco-auth", "login")...)
	require.Equal(t, 0, code, errOut)

	sec := filepath.Join(dir, "secrets.yaml")
	raw, err := os.ReadFile(sec)
	require.NoError(t, err)
	extra := "telegram_bot_token: \"bot\"\ncredential_profiles:\n  padrao-rb:\n    snmp: { version: v2c, community: \"c\" }\n"
	require.NoError(t, os.WriteFile(sec, append(raw, extra...), 0o600))

	// --force sem --netdisco-auth: continua login, e o resto do arquivo fica.
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_c.d")
	code, _, errOut = runArgs(t, append(base, "--force")...)
	require.Equal(t, 0, code, errOut)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"), sec)
	require.NoError(t, err)
	assert.Equal(t, config.NetdiscoAuthLogin, cfg.Netdisco.Auth)
	assert.Equal(t, "nbt_c.d", cfg.Secrets.NetBoxToken.Reveal())
	assert.Equal(t, "bot", cfg.Secrets.TelegramBotToken.Reveal())
	assert.Contains(t, cfg.Secrets.CredentialProfiles, "padrao-rb")
}

func TestSetupForceSecretsIlegivelOuNumerico(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_a.b")
	t.Setenv("PALANTIR_NETDISCO_TOKEN", "nd")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	// Ilegível: para, sem perder o que o instalador não pergunta.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secrets.yaml"), []byte("netbox_token: [quebrado\n"), 0o600))
	code, _, errOut := runArgs(t, "setup", "--dir", dir, "--non-interactive", "--force", "--netbox-url", "https://a.example",
		"--netdisco-url", "https://b.example", "--librenms-url", "https://c.example")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "mova-o para outro nome")
	var cfg *config.Config
	var err error

	// Valor numérico sem aspas vale como padrão no --force.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secrets.yaml"), []byte("netbox_token: \"nbt_a.b\"\nnetbox_webhook_secret: \"w\"\nnetdisco_token: \"nd\"\nlibrenms_token: 123456\n"), 0o600))
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "")
	code, _, errOut = runArgs(t, "setup", "--dir", dir, "--non-interactive", "--force", "--netbox-url", "https://a.example",
		"--netdisco-url", "https://b.example", "--librenms-url", "https://c.example")
	require.Equal(t, 0, code, errOut)
	cfg, err = config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "123456", cfg.Secrets.LibreNMSToken.Reveal())
}

func TestSetupForceParaSeNaoConsegueEditar(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", "nbt_a.b")
	t.Setenv("PALANTIR_NETDISCO_TOKEN", "nd")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	sec := filepath.Join(dir, "secrets.yaml")
	// Legível, mas com o token em bloco: a edição por linha não troca.
	before := "netbox_token: |\n  nbt_velho\nnetbox_webhook_secret: \"w\"\nnetdisco_token: \"nd\"\nlibrenms_token: \"ln\"\ncredential_profiles:\n  p:\n    snmp: { version: v2c, community: \"c\" }\n"
	require.NoError(t, os.WriteFile(sec, []byte(before), 0o600))
	code, _, errOut := runArgs(t, "setup", "--dir", dir, "--non-interactive", "--force", "--netbox-url", "https://a.example",
		"--netdisco-url", "https://b.example", "--librenms-url", "https://c.example")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "à mão")
	after, err := os.ReadFile(sec)
	require.NoError(t, err)
	assert.Equal(t, before, string(after), "nada perdido")
}

func TestSetupForceTrocaLoginPorTokenRemoveASenha(t *testing.T) {
	dir := t.TempDir()
	withSetupInput(t, "", false)
	t.Setenv("PALANTIR_NETBOX_TOKEN", " nbt_a.b ")
	t.Setenv("PALANTIR_NETDISCO_USERNAME", "leitura")
	t.Setenv("PALANTIR_NETDISCO_PASSWORD", " pw ")
	t.Setenv("PALANTIR_LIBRENMS_TOKEN", "ln")
	base := []string{"setup", "--dir", dir, "--non-interactive", "--netbox-url", "https://a.example", "--netdisco-url", "https://b.example", "--librenms-url", "https://c.example"}
	code, _, errOut := runArgs(t, append(base, "--netdisco-auth", "login")...)
	require.Equal(t, 0, code, errOut)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "nbt_a.b", cfg.Secrets.NetBoxToken.Reveal(), "token sem espaços")
	assert.Equal(t, " pw ", cfg.Secrets.NetdiscoPassword.Reveal(), "senha como digitada")

	t.Setenv("PALANTIR_NETDISCO_TOKEN", "nd")
	code, _, errOut = runArgs(t, append(base, "--force", "--netdisco-auth", "token")...)
	require.Equal(t, 0, code, errOut)
	raw, err := os.ReadFile(filepath.Join(dir, "secrets.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "netdisco_password")
	assert.NotContains(t, string(raw), "netdisco_username")
	assert.Contains(t, string(raw), "netdisco_token")
}
