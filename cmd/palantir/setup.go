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
	return strings.TrimSpace(line), nil
}

type setupAnswers struct {
	profile, listen, databaseURL, netboxURL, serviceUser, netdiscoURL, librenmsURL, importDir, importMode string
	netboxToken, netdiscoToken, librenmsToken, webhookSecret                                              string
}

// runSetup é o instalador: pergunta o perfil (produção ou testes) e os
// endereços das ferramentas, e grava config.yaml e secrets.yaml (0600)
// validados pelo config.Load. Tokens são pedidos sem eco ou lidos das
// variáveis PALANTIR_NETBOX_TOKEN, PALANTIR_NETDISCO_TOKEN e
// PALANTIR_LIBRENMS_TOKEN, nunca de flags (ficariam no histórico, R10).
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
	fs.StringVar(&a.librenmsURL, "librenms-url", "", "URL do LibreNMS")
	fs.StringVar(&a.importDir, "import-dir", "", "diretório das planilhas da importação")
	fs.StringVar(&a.importMode, "import-mode", "", "modes.import: dry-run ou apply quando palantir import roda sem --apply/--dry-run (padrão dry-run)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	cfgPath, secPath := filepath.Join(*dir, "config.yaml"), filepath.Join(*dir, "secrets.yaml")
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
	if raw, err := os.ReadFile(secPath); err == nil { //nolint:gosec // caminho do próprio secrets.yaml que será substituído
		var cur struct {
			NetBox   string `yaml:"netbox_token"`
			Webhook  string `yaml:"netbox_webhook_secret"`
			Netdisco string `yaml:"netdisco_token"`
			LibreNMS string `yaml:"librenms_token"`
		}
		if yaml.Unmarshal(raw, &cur) == nil {
			old = setupAnswers{netboxToken: cur.NetBox, webhookSecret: cur.Webhook, netdiscoToken: cur.Netdisco, librenmsToken: cur.LibreNMS}
		}
	}

	ask := newAsker(stdout, !*nonInteractive)
	ask.choice(&a.profile, "Perfil (producao ou testes)", profileProd, profileProd, profileTest)
	ask.text(&a.listen, "Endereço da API", "127.0.0.1:8080")
	ask.text(&a.databaseURL, "PostgreSQL (sem senha)", "postgres:///palantir?host=/var/run/postgresql")
	ask.text(&a.netboxURL, "URL do NetBox", "")
	ask.text(&a.serviceUser, "Usuário de serviço no NetBox", "palantir")
	ask.text(&a.netdiscoURL, "URL do Netdisco", "")
	ask.text(&a.librenmsURL, "URL do LibreNMS", "")
	ask.text(&a.importDir, "Diretório das planilhas da importação", "/var/lib/inet-palantir/import")
	ask.choice(&a.importMode, "Modo padrão da importação (dry-run ou apply)", "dry-run", "dry-run", "apply")
	ask.secret(&a.netboxToken, "Token v2 do NetBox (nbt_...)", "PALANTIR_NETBOX_TOKEN", old.netboxToken)
	ask.secret(&a.netdiscoToken, "Chave da API do Netdisco", "PALANTIR_NETDISCO_TOKEN", old.netdiscoToken)
	ask.secret(&a.librenmsToken, "Token da API do LibreNMS", "PALANTIR_LIBRENMS_TOKEN", old.librenmsToken)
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

	if err := os.MkdirAll(*dir, 0o750); err != nil {
		return fmt.Errorf("criar %s: %w", *dir, err)
	}
	// Grava em arquivos temporários, valida com o mesmo carregador do
	// serviço e só então troca: configuração inválida nunca fica no lugar.
	tmpCfg, tmpSec := cfgPath+".novo", secPath+".novo"
	defer func() { _ = os.Remove(tmpCfg); _ = os.Remove(tmpSec) }()
	if err := os.WriteFile(tmpCfg, []byte(configYAML(a)), 0o640); err != nil { //nolint:gosec // config.yaml não tem segredo; o grupo palantir lê
		return err
	}
	if err := os.WriteFile(tmpSec, []byte(secretsYAML(a)), 0o600); err != nil {
		return err
	}
	if _, err := config.Load(tmpCfg, tmpSec); err != nil {
		return fmt.Errorf("configuração gerada é inválida: %w", err)
	}
	// Com --force, os arquivos novos herdam dono e grupo dos atuais: o
	// install.sh deixa secrets.yaml do usuário palantir e config.yaml do
	// grupo palantir, e o serviço precisa continuar lendo os dois.
	for _, f := range [][2]string{{tmpSec, secPath}, {tmpCfg, cfgPath}} {
		if err := keepOwner(f[0], f[1]); err != nil {
			return err
		}
		if err := os.Rename(f[0], f[1]); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "\nGravados %s e %s (perfil %s).\n", cfgPath, secPath, a.profile)
	fmt.Fprintln(stdout, "Próximos passos: preencha as regras import.sites e import.roles no config.yaml,")
	fmt.Fprintln(stdout, "rode palantir migrate e depois palantir import (dry-run) para ver as planilhas.")
	return nil
}

// keepOwner dá a tmp o dono e o grupo de current, se current existir.
func keepOwner(tmp, current string) error {
	st, err := os.Stat(current)
	if err != nil {
		return nil //nolint:nilerr // arquivo novo: fica com o dono de quem roda
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if err := os.Lchown(tmp, int(sys.Uid), int(sys.Gid)); err != nil {
		return fmt.Errorf("manter dono de %s: %w", current, err)
	}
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

func (a *asker) line(prompt string) string {
	fmt.Fprint(a.out, prompt)
	s, err := a.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		a.err = err
	}
	if errors.Is(err, io.EOF) && s == "" {
		a.err = fmt.Errorf("entrada terminou antes de responder %q", strings.TrimSuffix(prompt, ": "))
	}
	return strings.TrimSpace(s)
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
func (a *asker) secret(v *string, label, env, current string) {
	if a.err != nil {
		return
	}
	if s := strings.TrimSpace(os.Getenv(env)); s != "" {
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
			s = a.line(prompt + ": ")
		}
		*v = cmp.Or(s, current)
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
	fmt.Fprintf(&b, "env: %s\nlisten: %s\ndatabase_url: %s\n\n", env, q(a.listen), q(a.databaseURL))
	fmt.Fprintf(&b, "netbox:\n  url: %s\n  service_username: %s\n", q(a.netboxURL), q(a.serviceUser))
	fmt.Fprintf(&b, "netdisco:\n  url: %s\nlibrenms:\n  url: %s\n\n", q(a.netdiscoURL), q(a.librenmsURL))
	fmt.Fprintf(&b, "modes:\n  import: %s\n  provision: dry-run\n  approve_pending: dry-run\n\n", a.importMode)
	b.WriteString("telegram:\n  mode: log\n\n")
	fmt.Fprintf(&b, "# Importação automática (ADR 0006). Device sem regra de site ou de role\n")
	fmt.Fprintf(&b, "# não é criado e vai para a planilha nao_resolvidos.csv.\n")
	fmt.Fprintf(&b, "import:\n  output_dir: %s\n", q(a.importDir))
	b.WriteString("  sites: []\n  #  - site: pop-centro          # slug do site no NetBox\n  #    name: \"-CENTRO-\"          # expressão no nome do device\n  #    subnets: [\"10.0.0.0/24\"]   # ou sub-rede da gerência\n")
	b.WriteString("  roles: []\n  #  - { role: rb, platforms: [routeros-v6, routeros-v7] }\n  #  - { role: sw, platforms: [huawei-vrp, datacom-dmos] }\n  #  - { role: olt, platforms: [zte-zxan, zte-titan] }\n")
	return b.String()
}

func secretsYAML(a setupAnswers) string {
	var b strings.Builder
	b.WriteString("# Gerado por palantir setup. Permissão 0600; nunca versionar (R10).\n")
	fmt.Fprintf(&b, "netbox_token: %s\nnetbox_webhook_secret: %s\nnetdisco_token: %s\nlibrenms_token: %s\n",
		q(a.netboxToken), q(a.webhookSecret), q(a.netdiscoToken), q(a.librenmsToken))
	return b.String()
}
