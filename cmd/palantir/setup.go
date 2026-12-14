package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// Perfis do instalador: produção (LXC) ou testes (laboratório).
const (
	profileProd = "producao"
	profileTest = "testes"
)

// setupIO é a entrada do instalador; substituída nos testes.
var setupIO = struct {
	in       io.Reader
	isTTY    func() bool
	noEchoFn func(prompt string, out io.Writer) (string, error)
}{in: os.Stdin, isTTY: stdinIsTTY, noEchoFn: readNoEcho}

func stdinIsTTY() bool {
	_, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TCGETS)
	return err == nil
}

// readNoEcho lê uma linha do terminal sem mostrar o que é digitado: tokens
// não ficam na tela nem no histórico do shell (R10).
func readNoEcho(prompt string, out io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", err
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return "", err
	}
	restore := func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }
	defer restore()
	// Ctrl-C no meio do prompt: o terminal volta a mostrar o que é digitado
	// antes de o processo sair (o defer não roda num sinal).
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-sigs:
			restore()
			fmt.Fprintln(out)
			os.Exit(130)
		case <-done:
		}
	}()
	fmt.Fprint(out, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Fprintln(out)
	if errors.Is(err, io.EOF) && line == "" {
		return "", errors.New("entrada terminou antes de informar o token")
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

type setupAnswers struct {
	profile, listen, databaseURL, netboxURL, serviceUser, netdiscoURL, netdiscoAuth, librenmsURL, importDir, importMode string
	netboxToken, netdiscoToken, netdiscoUser, netdiscoPassword, librenmsToken, webhookSecret                            string
}

// runSetup é o instalador: pergunta o perfil (produção ou testes) e os
// endereços das ferramentas, e grava config.yaml e secrets.yaml (0600)
// validados pelo config.Load. Tokens são pedidos sem eco ou lidos das
// variáveis PALANTIR_NETBOX_TOKEN, PALANTIR_NETDISCO_TOKEN (ou
// PALANTIR_NETDISCO_USERNAME e PALANTIR_NETDISCO_PASSWORD, com
// --netdisco-auth login) e PALANTIR_LIBRENMS_TOKEN, nunca de flags
// (ficariam no histórico, R10).
func runSetup(_ context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("setup", stdout)
	dir := fs.String("dir", "/etc/inet-palantir", "diretório de config.yaml e secrets.yaml")
	force := fs.Bool("force", false, "sobrescreve arquivos existentes")
	nonInteractive := fs.Bool("non-interactive", false, "não pergunta: usa as flags, os padrões e as variáveis de ambiente dos tokens")
	var a setupAnswers
	fs.StringVar(&a.profile, "profile", "", "producao ou testes")
	fs.StringVar(&a.listen, "listen", "", "endereço da API (padrão 127.0.0.1:8080)")
	fs.StringVar(&a.databaseURL, "database-url", "", "URL do PostgreSQL, sem senha (padrão: socket local com autenticação peer)")
	fs.StringVar(&a.netboxURL, "netbox-url", "", "URL do NetBox")
	fs.StringVar(&a.serviceUser, "netbox-user", "", "usuário de serviço do Palantir no NetBox (padrão palantir)")
	fs.StringVar(&a.netdiscoURL, "netdisco-url", "", "URL do Netdisco")
	fs.StringVar(&a.netdiscoAuth, "netdisco-auth", "", "autenticação no Netdisco: token (chave fixa) ou login (usuário e senha, chave renovada sozinha)")
	fs.StringVar(&a.librenmsURL, "librenms-url", "", "URL do LibreNMS")
	fs.StringVar(&a.importDir, "import-dir", "", "diretório das planilhas da importação")
	fs.StringVar(&a.importMode, "import-mode", "", "modes.import: dry-run ou apply quando palantir import roda sem --apply/--dry-run (padrão dry-run)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	cfgPath := resolveTarget(filepath.Join(*dir, "config.yaml"))
	secPath := resolveTarget(filepath.Join(*dir, "secrets.yaml"))
	if !*force {
		for _, p := range []string{cfgPath, secPath} {
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("%s já existe: use --force para sobrescrever", p)
			}
		}
	}

	// Com --force, os segredos atuais valem como padrão: trocar um endereço
	// não pode girar o segredo do webhook nem exigir os tokens de novo.
	var old setupAnswers
	oldSecrets, err := os.ReadFile(secPath) // #nosec G304 -- caminho do próprio secrets.yaml que será substituído
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Existe mas não dá para ler: regerar perderia o que o instalador
		// não pergunta.
		return fmt.Errorf("ler %s: %w", secPath, err)
	}
	if oldSecrets != nil {
		if m, err := secretsMap(oldSecrets); err == nil {
			for _, f := range setupSecretFields(&old) {
				if v := mapValue(m, f.key); v != nil && v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
					*f.v = v.Value
				}
			}
		} else {
			// Regerar perderia o que o instalador não pergunta (perfis,
			// Telegram, segredo do webhook).
			return fmt.Errorf("%s: %w; corrija o arquivo, ou mova-o para outro nome para gerar um novo", secPath, err)
		}
	}

	// A forma de autenticação no Netdisco também vem do config.yaml atual:
	// --force sem --netdisco-auth não pode trocar login por token.
	oldAuth := string(config.NetdiscoAuthToken)
	if raw, err := os.ReadFile(cfgPath); err == nil { // #nosec G304 -- caminho do próprio config.yaml que será substituído
		var cur struct {
			Netdisco struct {
				Auth string `yaml:"auth"`
			} `yaml:"netdisco"`
		}
		if yaml.Unmarshal(raw, &cur) == nil && cur.Netdisco.Auth != "" {
			oldAuth = cur.Netdisco.Auth
		}
	}

	ask := newAsker(stdout, !*nonInteractive)
	ask.choice(&a.profile, "Perfil (producao ou testes)", profileProd, profileProd, profileTest)
	ask.text(&a.listen, "Endereço da API", "127.0.0.1:8080")
	ask.text(&a.databaseURL, "PostgreSQL (sem senha)", "postgres:///palantir?host=/var/run/postgresql")
	ask.text(&a.netboxURL, "URL do NetBox", "")
	ask.text(&a.serviceUser, "Usuário de serviço no NetBox", "palantir")
	ask.text(&a.netdiscoURL, "URL do Netdisco", "")
	ask.choice(&a.netdiscoAuth, "Autenticação no Netdisco (token ou login)", oldAuth, string(config.NetdiscoAuthToken), string(config.NetdiscoAuthLogin))
	ask.text(&a.librenmsURL, "URL do LibreNMS", "")
	ask.text(&a.importDir, "Diretório das planilhas da importação", "/var/lib/inet-palantir/import")
	ask.choice(&a.importMode, "Modo padrão da importação (dry-run ou apply)", "dry-run", "dry-run", "apply")
	ask.secret(&a.netboxToken, "netbox_token", "Token v2 do NetBox (nbt_...)", "PALANTIR_NETBOX_TOKEN", old.netboxToken)
	if a.netdiscoAuth == string(config.NetdiscoAuthLogin) {
		if u := strings.TrimSpace(os.Getenv("PALANTIR_NETDISCO_USERNAME")); u != "" {
			a.netdiscoUser = u
		}
		ask.text(&a.netdiscoUser, "Usuário de leitura no Netdisco (sem admin)", old.netdiscoUser)
		ask.secret(&a.netdiscoPassword, "netdisco_password", "Senha desse usuário no Netdisco", "PALANTIR_NETDISCO_PASSWORD", old.netdiscoPassword)
	} else {
		ask.secret(&a.netdiscoToken, "netdisco_token", "Chave da API do Netdisco", "PALANTIR_NETDISCO_TOKEN", old.netdiscoToken)
	}
	ask.secret(&a.librenmsToken, "librenms_token", "Token da API do LibreNMS", "PALANTIR_LIBRENMS_TOKEN", old.librenmsToken)
	if ask.err != nil {
		return ask.err
	}
	a.webhookSecret = cmp.Or(strings.TrimSpace(os.Getenv("PALANTIR_NETBOX_WEBHOOK_SECRET")), old.webhookSecret)
	if a.webhookSecret == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		a.webhookSecret = hex.EncodeToString(b) // configurar o mesmo no webhook do NetBox (0.4)
	}

	for _, d := range []string{*dir, filepath.Dir(cfgPath), filepath.Dir(secPath)} {
		// Diretório precisa do bit x: 0750 é o layout de deploy-lxc.md.
		// nosemgrep: incorrect-default-permission
		if err := os.MkdirAll(d, 0o750); err != nil {
			return fmt.Errorf("criar %s: %w", d, err)
		}
	}
	secrets := []byte(secretsYAML(a))
	if oldSecrets != nil {
		// --force: atualiza as chaves perguntadas no arquivo atual, sem
		// perder o que o instalador não pergunta (perfis de credencial,
		// token do Telegram, a outra forma de autenticação no Netdisco).
		// Arquivo ilegível já foi descartado acima; legível mas fora do que
		// a edição por linha aceita, o instalador para em vez de perder
		// essas chaves.
		merged, err := mergeSecrets(oldSecrets, a)
		if err != nil {
			return fmt.Errorf("%w; ajuste o secrets.yaml à mão ou use palantir secret set", err)
		}
		secrets = merged
	}
	// Temporários validados com o mesmo carregador do serviço antes de
	// substituir os atuais.
	tmpCfg, err := writeTemp(cfgPath, []byte(configYAML(a)), 0o640)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmpCfg) }()
	tmpSec, err := writeTemp(secPath, secrets, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmpSec) }()
	if _, err := config.Load(tmpCfg, tmpSec); err != nil {
		msg := strings.NewReplacer(tmpCfg, cfgPath, tmpSec, secPath).Replace(err.Error())
		return fmt.Errorf("configuração gerada é inválida: %s", msg)
	}
	for _, f := range [][2]string{{tmpSec, secPath}, {tmpCfg, cfgPath}} {
		if err := commitTemp(f[0], f[1]); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "\nGravados %s e %s (perfil %s).\n", cfgPath, secPath, a.profile)
	fmt.Fprintln(stdout, "Próximos passos: preencha as regras import.sites e import.roles no config.yaml,")
	fmt.Fprintln(stdout, "rode palantir migrate e depois palantir import (dry-run) para ver as planilhas.")
	return nil
}

// asker faz as perguntas do instalador; o primeiro erro interrompe as demais.
type asker struct {
	out         io.Writer
	interactive bool
	in          *bufio.Reader
	err         error
}

func newAsker(out io.Writer, interactive bool) *asker {
	return &asker{out: out, interactive: interactive, in: bufio.NewReader(setupIO.in)}
}

func (a *asker) line(prompt string) string { return strings.TrimSpace(a.rawLine(prompt)) }

// rawLine lê uma resposta sem a quebra de linha, com os espaços.
func (a *asker) rawLine(prompt string) string {
	fmt.Fprint(a.out, prompt)
	s, err := a.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		a.err = err
	}
	if errors.Is(err, io.EOF) && s == "" {
		a.err = fmt.Errorf("entrada terminou antes de responder %q", strings.TrimSuffix(prompt, ": "))
	}
	return strings.TrimRight(s, "\r\n")
}

func (a *asker) text(v *string, label, def string) {
	if a.err != nil || *v != "" {
		return
	}
	if !a.interactive {
		if def == "" {
			a.err = fmt.Errorf("%s: obrigatório com --non-interactive", label)
		}
		*v = def
		return
	}
	prompt := label + ": "
	if def != "" {
		prompt = fmt.Sprintf("%s [%s]: ", label, def)
	}
	for a.err == nil {
		s := a.line(prompt)
		if s == "" {
			s = def
		}
		if s != "" {
			*v = s
			return
		}
	}
}

func (a *asker) choice(v *string, label, def string, options ...string) {
	a.text(v, label, def)
	for a.err == nil && !slices.Contains(options, *v) {
		if !a.interactive {
			a.err = fmt.Errorf("%s: %q inválido (%s)", label, *v, strings.Join(options, " ou "))
			return
		}
		fmt.Fprintf(a.out, "  use %s\n", strings.Join(options, " ou "))
		*v = ""
		a.text(v, label, def)
	}
}

// secret pede um token: da variável de ambiente, ou sem eco no terminal.
// current é o valor do secrets.yaml existente (setup --force): Enter o
// mantém, e sem terminal interativo ele é usado direto.
func (a *asker) secret(v *string, key, label, env, current string) {
	if a.err != nil {
		return
	}
	// Mesma normalização do palantir secret set (normalizeSecret).
	if s := normalizeSecret(key, os.Getenv(env)); s != "" {
		*v = s
		return
	}
	if !a.interactive {
		if current == "" {
			a.err = fmt.Errorf("%s: defina %s com --non-interactive", label, env)
		}
		*v = current
		return
	}
	prompt := label
	if current != "" {
		prompt += " (Enter mantém o atual)"
	}
	for a.err == nil && *v == "" {
		var s string
		if setupIO.isTTY() {
			var err error
			if s, err = setupIO.noEchoFn(prompt+" (não aparece na tela): ", a.out); err != nil {
				a.err = err
				return
			}
		} else {
			s = a.rawLine(prompt + ": ")
		}
		*v = cmp.Or(normalizeSecret(key, s), current)
	}
}

// q devolve o valor como string YAML entre aspas (JSON é YAML válido).
func q(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func configYAML(a setupAnswers) string {
	env := config.EnvProd
	if a.profile == profileTest {
		env = config.EnvLab
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Gerado por palantir setup (perfil %s). Referência: docs/tecnico/configuracao.md.\n", a.profile)
	fmt.Fprintf(&b, "env: %s\nlisten: %s\ndatabase_url: %s\n", env, q(a.listen), q(a.databaseURL))
	if a.profile == profileProd {
		// Produção guarda configurações e segredos no banco (ADR 0009): na
		// primeira subida, os grupos abaixo e o secrets.yaml são importados.
		b.WriteString("config_storage: database\n")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "netbox:\n  url: %s\n  service_username: %s\n", q(a.netboxURL), q(a.serviceUser))
	fmt.Fprintf(&b, "netdisco:\n  url: %s\n  auth: %s\nlibrenms:\n  url: %s\n\n", q(a.netdiscoURL), a.netdiscoAuth, q(a.librenmsURL))
	fmt.Fprintf(&b, "modes:\n  import: %s\n  provision: dry-run\n  approve_pending: dry-run\n\n", a.importMode)
	b.WriteString("telegram:\n  mode: log\n\n")
	fmt.Fprintf(&b, "# Importação automática (ADR 0006). Device sem regra de site ou de role\n")
	fmt.Fprintf(&b, "# não é criado e vai para a planilha nao_resolvidos.csv.\n")
	fmt.Fprintf(&b, "import:\n  output_dir: %s\n", q(a.importDir))
	b.WriteString("  sites: []\n  #  - site: pop-centro          # slug do site no NetBox\n  #    name: \"-CENTRO-\"          # expressão no nome do device\n  #    subnets: [\"10.0.0.0/24\"]   # ou sub-rede da gerência\n")
	b.WriteString("  roles: []\n  #  - { role: rb, platforms: [routeros-v6, routeros-v7] }\n  #  - { role: sw, platforms: [huawei-vrp, datacom-dmos] }\n  #  - { role: olt, platforms: [zte-zxan, zte-titan] }\n")
	return b.String()
}

// setupSecretField liga uma chave do secrets.yaml a um campo das respostas.
type setupSecretField struct {
	key string
	v   *string
}

// setupSecretFields são as chaves do secrets.yaml que o instalador conhece,
// na ordem em que são gravadas: uma lista só para ler (--force) e gravar.
func setupSecretFields(a *setupAnswers) []setupSecretField {
	return []setupSecretField{
		{"netbox_token", &a.netboxToken},
		{"netbox_webhook_secret", &a.webhookSecret},
		{"netdisco_token", &a.netdiscoToken},
		{"netdisco_username", &a.netdiscoUser},
		{"netdisco_password", &a.netdiscoPassword},
		{"librenms_token", &a.librenmsToken},
	}
}

// secretValues são as chaves que o instalador grava: as do Netdisco só da
// forma de autenticação escolhida.
func secretValues(a setupAnswers) [][2]string {
	login := a.netdiscoAuth == string(config.NetdiscoAuthLogin)
	var kv [][2]string
	for _, f := range setupSecretFields(&a) {
		switch f.key {
		case "netdisco_token":
			if login {
				continue
			}
		case "netdisco_username", "netdisco_password":
			if !login {
				continue
			}
		}
		kv = append(kv, [2]string{f.key, *f.v})
	}
	return kv
}

// mergeSecrets grava as respostas no secrets.yaml atual e tira as
// credenciais do Netdisco da forma que deixou de ser usada (a senha vale
// mais que um token e não deve ficar no disco sem uso).
func mergeSecrets(raw []byte, a setupAnswers) ([]byte, error) {
	var err error
	for _, kv := range secretValues(a) {
		if raw, err = updateSecretText(raw, kv[0], kv[1]); err != nil {
			return nil, fmt.Errorf("atualizar o secrets.yaml atual: %w", err)
		}
	}
	unused := []string{"netdisco_username", "netdisco_password"}
	if a.netdiscoAuth == string(config.NetdiscoAuthLogin) {
		unused = []string{"netdisco_token"}
	}
	for _, k := range unused {
		if raw, err = removeSecretText(raw, k); err != nil {
			return nil, fmt.Errorf("atualizar o secrets.yaml atual: %w", err)
		}
	}
	return raw, nil
}

func secretsYAML(a setupAnswers) string {
	var b strings.Builder
	b.WriteString("# Gerado por palantir setup. Permissão 0600; nunca versionar (R10).\n")
	for _, kv := range secretValues(a) {
		fmt.Fprintf(&b, "%s: %s\n", kv[0], q(kv[1]))
	}
	return b.String()
}
