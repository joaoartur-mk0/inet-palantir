package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/crypto/bcrypt"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Ambientes aceitos em env.
const (
	EnvProd  = "prod"
	EnvLab   = "lab"
	EnvLocal = "local"
)

// Modos do Telegram.
const (
	TelegramSend = "send"
	TelegramLog  = "log"
)

// minSchedule é o menor intervalo aceito em schedules (R12: nada de laço sem intervalo).
const minSchedule = time.Minute

// Config espelha /etc/inet-palantir/config.yaml (desenvolvimento.md, seção 3.2).
type Config struct {
	Env    string `yaml:"env"`
	Listen string `yaml:"listen"`
	// Storage diz onde ficam os grupos de SettingKeys e os segredos: file
	// (config.yaml e secrets.yaml, padrão) ou database (ADR 0009).
	Storage string `yaml:"config_storage"`
	// TrustedProxies são os proxies reversos (o Caddy do LXC) cujo
	// X-Forwarded-For vale como origem da requisição. Requisição de outro
	// endereço usa o IP da conexão.
	TrustedProxies []string    `yaml:"trusted_proxies"`
	DatabaseURL    string      `yaml:"database_url"`
	NetBox         NetBox      `yaml:"netbox"`
	Netdisco       Netdisco    `yaml:"netdisco"`
	LibreNMS       Endpoint    `yaml:"librenms"`
	Modes          Modes       `yaml:"modes"`
	Provision      Provision   `yaml:"provision"`
	Reconcile      Reconcile   `yaml:"reconcile"`
	Import         Import      `yaml:"import"`
	Collectors     Collectors  `yaml:"collectors"`
	VLANPath       VLANPath    `yaml:"vlanpath"`
	Schedules      Schedules   `yaml:"schedules"`
	Concurrency    Concurrency `yaml:"concurrency"`
	Telegram       Telegram    `yaml:"telegram"`
	Portal         Portal      `yaml:"portal"`

	// Secrets vem de secrets.yaml, nunca de config.yaml.
	Secrets Secrets `yaml:"-"`
}

// Endpoint é uma ferramenta integrada acessada por HTTP.
type Endpoint struct {
	URL string `yaml:"url"`
	API `yaml:",inline"`
}

// API limita a carga do Palantir sobre uma ferramenta (R12).
type API struct {
	// Concurrency é o máximo de requisições simultâneas.
	Concurrency int `yaml:"concurrency"`
	// Timeout vale para cada requisição, da conexão ao fim da resposta.
	Timeout time.Duration `yaml:"timeout"`
}

// Netdisco é a fonte de topologia L2. A autenticação pode ser por chave de
// API fixa (netdisco_token) ou por login: o Palantir pede a chave em
// POST /login com usuário e senha e pede outra quando ela expira.
type Netdisco struct {
	Endpoint `yaml:",inline"`
	Auth     NetdiscoAuth `yaml:"auth"`
	// DeviceAuth é o device_auth do deployment.yml mantido pelo Palantir
	// (M4.18, ADR 0011).
	DeviceAuth NetdiscoDeviceAuth `yaml:"device_auth"`
}

// NetdiscoDeviceAuth liga a manutenção, pelo Palantir, do bloco do
// device_auth no deployment.yml do Netdisco 2 (ADR 0011): uma entrada por
// device do cadastro, com a community do próprio device. O Netdisco não tem
// API para isso; o Palantir grava o arquivo por SSH no host do Netdisco e
// reinicia o backend. Desligado por padrão.
type NetdiscoDeviceAuth struct {
	Enabled bool `yaml:"enabled"`
	// Host é host[:porta] do SSH do servidor do Netdisco (porta 22 se
	// omitida).
	Host string `yaml:"host"`
	// User é o usuário de serviço no host, só com permissão de gravar o
	// arquivo e de reiniciar o backend (sudo restrito).
	User string `yaml:"user"`
	// File é o caminho absoluto do deployment.yml; FileOwner, o usuário (e
	// grupo) do Netdisco, dono do arquivo. O usuário de serviço lê e troca o
	// arquivo por sudo restrito a comandos fixos (ADR 0011).
	File      string `yaml:"file"`
	FileOwner string `yaml:"file_owner"`
	// KeyFile é a chave privada SSH (0600, fora do banco e do Git, R10);
	// KnownHosts fixa a chave do host (sem ela, nada conecta).
	KeyFile    string `yaml:"key_file"`
	KnownHosts string `yaml:"known_hosts"`
	// Service é a unidade systemd reiniciada depois de gravar o arquivo.
	Service string `yaml:"service"`
	// Timeout vale para cada conexão e comando (R12).
	Timeout time.Duration `yaml:"timeout"`
	// RestartInterval é o menor intervalo entre dois reinícios do backend
	// (cada reinício interrompe os jobs em curso no Netdisco).
	RestartInterval time.Duration `yaml:"restart_interval"`
}

// MaxDeviceAuthTimeout é o maior netdisco.device_auth.timeout aceito (R12).
const MaxDeviceAuthTimeout = maxDeviceAuthTimeout

// Limites do device_auth do Netdisco (R12).
const (
	maxDeviceAuthTimeout  = 5 * time.Minute
	minDeviceAuthInterval = time.Minute
)

var (
	safeUnixPath    = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
	safeUnixUser    = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
	safeSystemdUnit = regexp.MustCompile(`^[A-Za-z0-9@._-]+$`)
)

// validate confere o bloco quando ligado: os caminhos entram nos comandos
// remotos, então só aceitam caracteres sem significado para o shell.
func (d NetdiscoDeviceAuth) validate(add func(format string, a ...any)) {
	if !d.Enabled {
		return
	}
	host, port, err := net.SplitHostPort(d.Host)
	if err != nil {
		host, port = d.Host, "22"
	}
	if host == "" || strings.ContainsAny(host, " /") {
		add("netdisco.device_auth.host: obrigatório (host ou host:porta do SSH do Netdisco)")
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		add("netdisco.device_auth.host: porta %q inválida", port)
	}
	for _, e := range []named[string]{{"user", d.User}, {"file_owner", d.FileOwner}} {
		if !safeUnixUser.MatchString(e.v) {
			add("netdisco.device_auth.%s: obrigatório, usuário Unix (letras minúsculas, dígitos, _ e -)", e.name)
		}
	}
	for _, e := range []named[string]{{"file", d.File}, {"key_file", d.KeyFile}, {"known_hosts", d.KnownHosts}} {
		if !safeUnixPath.MatchString(e.v) || strings.Contains(e.v, "..") {
			add("netdisco.device_auth.%s: caminho absoluto obrigatório, sem espaço nem \"..\"", e.name)
		}
	}
	if !safeSystemdUnit.MatchString(d.Service) {
		add("netdisco.device_auth.service: unidade systemd obrigatória (ex.: netdisco-backend)")
	}
	if d.Timeout <= 0 || d.Timeout > maxDeviceAuthTimeout {
		add("netdisco.device_auth.timeout: deve ser maior que zero e no máximo %s (R12)", maxDeviceAuthTimeout)
	}
	if d.RestartInterval < minDeviceAuthInterval {
		add("netdisco.device_auth.restart_interval: mínimo %s", minDeviceAuthInterval)
	}
}

// NetdiscoAuth é a forma de autenticação no Netdisco.
type NetdiscoAuth string

const (
	// NetdiscoAuthToken usa netdisco_token do secrets.yaml (padrão).
	NetdiscoAuthToken NetdiscoAuth = "token"
	// NetdiscoAuthLogin usa netdisco_username e netdisco_password.
	NetdiscoAuthLogin NetdiscoAuth = "login"
)

// Limites aceitos para API (R12).
const (
	maxAPIConcurrency = 32
	maxAPITimeout     = 5 * time.Minute
)

// NetBox é a fonte da verdade.
type NetBox struct {
	URL string `yaml:"url"`
	API `yaml:",inline"`
	// ServiceUsername é o usuário do Palantir no NetBox; webhooks gerados por
	// ele são ignorados (R6).
	ServiceUsername string `yaml:"service_username"`
	// WebhookSources são os IPs ou sub-redes de onde o NetBox envia os
	// webhooks; de outra origem, o webhook é recusado. Vazio recusa todos.
	WebhookSources []string `yaml:"webhook_sources"`
}

// Modes define, por fluxo, se as gravações externas são simuladas (R2).
type Modes struct {
	Import         model.Mode `yaml:"import"`
	Provision      model.Mode `yaml:"provision"`
	ApprovePending model.Mode `yaml:"approve_pending"`
	// Reconcile é o modo do reconcile (M4.1), agendado e manual: em
	// dry-run o ciclo só registra a execução (ADR 0004, ADR 0006).
	Reconcile model.Mode `yaml:"reconcile"`
}

// Provision configura o provisionamento no LibreNMS e no Netdisco (0.4).
type Provision struct {
	// RemovalGrace é a carência entre desativar um device em
	// decommissioning (ou excluído do NetBox) e removê-lo (R8).
	RemovalGrace time.Duration `yaml:"removal_grace"`
	// Concurrency é o máximo de jobs de provisionamento ao mesmo tempo
	// (fila provision, R12).
	Concurrency int `yaml:"concurrency"`
	// JobTimeout é o prazo de cada job de provisionamento (R12).
	JobTimeout time.Duration `yaml:"job_timeout"`
	// RetryMax é a maior espera entre tentativas de um device que ainda não
	// chegou às duas ferramentas (provision_retry, M4.11): 5 min, 15 min,
	// 1 h e depois RetryMax, sem limite de tentativas.
	RetryMax time.Duration `yaml:"retry_max"`
}

// Reconcile configura o job reconcile do serve (M4.1). O intervalo fica em
// schedules.reconcile e o modo em modes.reconcile.
type Reconcile struct {
	// JobTimeout é o prazo de cada ciclo agendado ou por evento (R12).
	JobTimeout time.Duration `yaml:"job_timeout"`
	// LinkAbsenceGrace é quanto tempo uma conexão do NetBox (cabo ou
	// wireless link) fica sem ser vista antes de passar para
	// decommissioning (M4.7). Nunca é apagada (R4).
	LinkAbsenceGrace time.Duration `yaml:"link_absence_grace"`
}

// VLANPath configura os caminhos de VLAN (M6.1).
type VLANPath struct {
	// Origins são as origens que o SNMP não mostra (PPPoE, DHCP, upstream):
	// somam-se aos gateways observados (interface de VLAN com IP).
	Origins []VLANOrigin `yaml:"origins"`
}

// VLANOrigin é uma origem de VLAN declarada.
type VLANOrigin struct {
	VLAN      int    `yaml:"vlan"`
	Device    string `yaml:"device"`
	Interface string `yaml:"interface"`
	Kind      string `yaml:"kind"` // pppoe, dhcp ou declarada
}

// declaredKinds são os tipos aceitos numa origem declarada; gateway é
// sempre observado.
var declaredKinds = []model.OriginKind{model.OriginPPPoE, model.OriginDHCP, model.OriginDeclarada}

// Declared devolve as origens declaradas no formato do modelo, sem espaços
// nas pontas e com o tipo padrão. O nome do device e da interface são
// casados com a visão em vlanpath.Compute. Só deve ser chamada numa
// configuração validada.
func (v VLANPath) Declared() []model.VLANOrigin {
	out := make([]model.VLANOrigin, 0, len(v.Origins))
	for _, o := range v.Origins {
		out = append(out, model.VLANOrigin{
			VLAN:   uint16(o.VLAN), // #nosec G115 -- 1..4094 conferido em Validate
			Device: strings.TrimSpace(o.Device), Interface: strings.TrimSpace(o.Interface),
			Kind: model.OriginKind(cmp.Or(strings.TrimSpace(o.Kind), string(model.OriginDeclarada))),
		})
	}
	return out
}

// minLinkAbsenceGrace é a menor carência para retirar uma conexão: uma
// queda curta ou um ciclo com falha não a retiram.
const minLinkAbsenceGrace = time.Hour

// maxReconcileJobTimeout limita o prazo de um ciclo do reconcile (R12).
const maxReconcileJobTimeout = time.Hour

// Limites do provisionamento (R12).
const (
	maxProvisionConcurrency = 32
	maxProvisionJobTimeout  = 30 * time.Minute
)

// Limites de provision.retry_max: nada de sondar o device sem intervalo
// (R12) nem deixar um device fora das ferramentas por mais de um dia.
const (
	minRetryMax = 15 * time.Minute
	maxRetryMax = 24 * time.Hour
)

// minRemovalGrace impede remoção quase imediata (R8).
const minRemovalGrace = time.Hour

// Collectors controla a coleta direta, desligada por padrão (R13, seção 3.7).
type Collectors struct {
	Enabled      bool     `yaml:"enabled"`
	RouterOSAPI  bool     `yaml:"routeros_api"`
	SSH          bool     `yaml:"ssh"`
	AllowedSites []string `yaml:"allowed_sites"`
}

// CollectMethod é o método de coleta direta de um device (custom field palantir_collect).
type CollectMethod string

// Métodos de coleta direta.
const (
	CollectOff CollectMethod = "off"
	CollectAPI CollectMethod = "api"
	CollectSSH CollectMethod = "ssh"
)

// Allows informa se a configuração global permite a coleta direta pelo método
// no site. É a parte de configuração da dupla habilitação (R13); o custom
// field palantir_collect do device é conferido pelo seletor de coleta.
func (c Collectors) Allows(m CollectMethod, site string) bool {
	if !c.Enabled {
		return false
	}
	switch m {
	case CollectAPI:
		if !c.RouterOSAPI {
			return false
		}
	case CollectSSH:
		if !c.SSH {
			return false
		}
	default:
		return false
	}
	return len(c.AllowedSites) == 0 || slices.Contains(c.AllowedSites, site)
}

// Schedules define a periodicidade dos jobs.
type Schedules struct {
	Reconcile       time.Duration `yaml:"reconcile"`
	CollectRouterOS time.Duration `yaml:"collect_routeros"`
	CollectHuawei   time.Duration `yaml:"collect_huawei"`
	CollectZTE      time.Duration `yaml:"collect_zte"`
	DailySummary    string        `yaml:"daily_summary"` // HH:MM, horário local
}

// Concurrency limita a carga na rede (R12).
type Concurrency struct {
	Collectors       int           `yaml:"collectors"`
	PerDeviceTimeout time.Duration `yaml:"per_device_timeout"`
}

// Telegram configura o envio de avisos e do resumo diário.
type Telegram struct {
	Mode   string `yaml:"mode"`
	ChatID string `yaml:"chat_id"`
}

// Portal configura o endereço público e onde ficam as páginas geradas.
type Portal struct {
	BaseURL   string `yaml:"base_url"`
	OutputDir string `yaml:"output_dir"`
	// Sources são os IPs ou sub-redes de onde o portal aceita acesso (a rede
	// do NOC); vazio aceita qualquer origem que passe pelo proxy. Segunda
	// barreira, além do Caddy (M4.2).
	Sources []string   `yaml:"sources"`
	Auth    PortalAuth `yaml:"auth"`
}

// PortalAuth configura a autenticação do portal, feita pelo proxy reverso
// (desenvolvimento.md, seção 6.3): o Palantir só lê o usuário que o proxy
// repassa, e só de uma conexão vinda de trusted_proxies.
type PortalAuth struct {
	// Mode é quem autentica: proxy (padrão, o proxy reverso repassa o
	// usuário em UserHeader) ou basic (o próprio Palantir pede usuário e
	// senha, contra portal_users do secrets.yaml, para acesso direto pelo
	// IP sem proxy).
	Mode string `yaml:"mode"`
	// UserHeader é o cabeçalho com o usuário autenticado pelo proxy.
	UserHeader string `yaml:"user_header"`
	// ApproverUsers têm o papel approver; os demais usuários autenticados
	// são viewer.
	ApproverUsers []string `yaml:"approver_users"`
	// DevUser é o usuário usado sem proxy, só com env: local (ambiente
	// Docker de teste).
	DevUser string `yaml:"dev_user"`
}

// Modos de autenticação do portal (portal.auth.mode).
const (
	PortalAuthProxy = "proxy"
	PortalAuthBasic = "basic"
)

// Secrets espelha /etc/inet-palantir/secrets.yaml (seção 3.3).
type Secrets struct {
	NetBoxToken         Secret `yaml:"netbox_token"`
	NetBoxWebhookSecret Secret `yaml:"netbox_webhook_secret"`
	NetdiscoToken       Secret `yaml:"netdisco_token"`
	NetdiscoUsername    Secret `yaml:"netdisco_username"`
	NetdiscoPassword    Secret `yaml:"netdisco_password"`
	// NetdiscoCLIUsername e NetdiscoCLIPassword são o usuário de login dos
	// comandos manuais (import, collect, check): com o mesmo usuário do
	// serve, um login pode invalidar a chave do outro (0.4).
	NetdiscoCLIUsername Secret                       `yaml:"netdisco_cli_username"`
	NetdiscoCLIPassword Secret                       `yaml:"netdisco_cli_password"`
	LibreNMSToken       Secret                       `yaml:"librenms_token"`
	TelegramBotToken    Secret                       `yaml:"telegram_bot_token"`
	CredentialProfiles  map[string]CredentialProfile `yaml:"credential_profiles"`
	// PortalUsers são os usuários do portal com portal.auth.mode: basic:
	// nome → hash bcrypt da senha (palantir secret set-user), nunca a senha.
	PortalUsers map[string]Secret `yaml:"portal_users"`
}

// CredentialProfile agrupa as credenciais referenciadas pelo custom field
// credential_profile do device. O NetBox guarda só o nome do perfil (R10).
type CredentialProfile struct {
	SNMP     *SNMPCredential     `yaml:"snmp"`
	RouterOS *RouterOSCredential `yaml:"routeros"`
	SSH      *SSHCredential      `yaml:"ssh"`
	// Telnet é aceito desde a 0.5.3 (cadastro pelo portal); a coleta por
	// Telnet entra na 0.6, com usuário só de leitura (R1).
	Telnet *TelnetCredential `yaml:"telnet"`
}

// SNMPCredential é a credencial SNMP usada no cadastro do LibreNMS.
type SNMPCredential struct {
	Version   string `yaml:"version"`
	Community Secret `yaml:"community"`
}

// RouterOSCredential é a credencial da API RouterOS.
type RouterOSCredential struct {
	User      string `yaml:"user"`
	Password  Secret `yaml:"password"`
	Transport string `yaml:"transport"` // api-ssl | rest
}

// SSHCredential é a credencial SSH (Huawei, ZTE).
type SSHCredential struct {
	User     string `yaml:"user"`
	Password Secret `yaml:"password"`
}

// TelnetCredential é a credencial Telnet, só de leitura.
type TelnetCredential struct {
	User     string `yaml:"user"`
	Password Secret `yaml:"password"`
}

// Defaults devolve a configuração padrão: simulação em todos os fluxos,
// coleta direta desligada e Telegram só no log.
func Defaults() Config {
	return Config{
		Listen:         "127.0.0.1:8080",
		Storage:        StorageFile,
		TrustedProxies: []string{"127.0.0.1", "::1"},
		Modes: Modes{
			Import:         model.DryRun,
			Provision:      model.DryRun,
			ApprovePending: model.DryRun,
			Reconcile:      model.DryRun,
		},
		Schedules: Schedules{
			Reconcile:       2 * time.Minute, // decisão de 2026-11-30
			CollectRouterOS: time.Hour,
			CollectHuawei:   time.Hour,
			CollectZTE:      6 * time.Hour,
			DailySummary:    "08:00",
		},
		NetBox: NetBox{API: API{Concurrency: 4, Timeout: 30 * time.Second}},
		Netdisco: Netdisco{Endpoint: Endpoint{API: API{Concurrency: 2, Timeout: 30 * time.Second}}, Auth: NetdiscoAuthToken,
			DeviceAuth: NetdiscoDeviceAuth{FileOwner: "netdisco", Service: "netdisco-backend", Timeout: 30 * time.Second, RestartInterval: 10 * time.Minute}},
		LibreNMS: Endpoint{API: API{Concurrency: 2, Timeout: 30 * time.Second}},
		Concurrency: Concurrency{
			Collectors:       8,
			PerDeviceTimeout: 60 * time.Second,
		},
		Telegram:  Telegram{Mode: TelegramLog},
		Provision: Provision{RemovalGrace: 7 * 24 * time.Hour, Concurrency: 4, JobTimeout: 5 * time.Minute, RetryMax: 6 * time.Hour},
		Portal:    Portal{OutputDir: "/var/lib/inet-palantir/portal", Auth: PortalAuth{Mode: PortalAuthProxy, UserHeader: "X-Forwarded-User"}},
		Import:    Import{OutputDir: "/var/lib/inet-palantir/import", RetentionRuns: 30},
		Reconcile: Reconcile{JobTimeout: 10 * time.Minute, LinkAbsenceGrace: 24 * time.Hour},
	}
}

// Load lê config.yaml e secrets.yaml, aplica os padrões e valida. Campos
// desconhecidos são erro, para que um erro de digitação não desligue uma
// proteção em silêncio. Mensagens de erro nunca contêm valores de segredos.
func Load(configPath, secretsPath string) (*Config, error) {
	cfg, _, err := LoadFiles(configPath, secretsPath)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func decodeStrict(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	// Um segundo documento (depois de "---") seria ignorado em silêncio.
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("mais de um documento YAML no arquivo (separador ---); use um só")
	}
	return nil
}

// Database é o que palantir migrate precisa da configuração.
type Database struct {
	Env         string
	DatabaseURL string
}

// LoadDatabase lê só o necessário para migrar o banco: config.yaml com as
// mesmas regras de leitura (campos desconhecidos são erro), validando
// apenas env e database_url. Não lê secrets.yaml.
func LoadDatabase(configPath string) (*Database, error) {
	cfg := Defaults()
	raw, err := os.ReadFile(configPath) // #nosec G304 -- caminho informado pelo operador
	if err != nil {
		return nil, fmt.Errorf("ler configuração: %w", err)
	}
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("configuração %s: %w", configPath, err)
	}
	if err := validateDatabaseURL(cfg.DatabaseURL); err != nil {
		return nil, fmt.Errorf("configuração inválida: database_url: %w", err)
	}
	return &Database{Env: cfg.Env, DatabaseURL: cfg.DatabaseURL}, nil
}

// checkSecretsPermission exige que secrets.yaml não seja legível por grupo
// nem por outros (permissão 600 ou mais restrita).
func checkSecretsPermission(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("ler segredos: %w", err)
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("segredos %s: permissão %04o é aberta demais; use 0600", path, perm)
	}
	return nil
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

// sanitizeYAMLError troca o erro do decodificador, que pode citar o valor
// lido, por uma mensagem apenas com as linhas afetadas (R10).
func sanitizeYAMLError(err error) error {
	if se, ok := errors.AsType[*secretError](err); ok {
		return se // já é seguro: linha e mensagem fixa
	}
	var lines []string
	for _, m := range yamlLine.FindAllStringSubmatch(err.Error(), -1) {
		if !slices.Contains(lines, m[1]) {
			lines = append(lines, m[1])
		}
	}
	if len(lines) == 0 {
		return errors.New("conteúdo inválido")
	}
	return fmt.Errorf("conteúdo inválido na linha %s", strings.Join(lines, ", "))
}

// Validate confere a configuração inteira e devolve todos os problemas de uma vez.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	switch c.Env {
	case EnvProd, EnvLab, EnvLocal:
	case "":
		add("env: obrigatório (%s, %s ou %s)", EnvProd, EnvLab, EnvLocal)
	default:
		add("env: %q inválido (%s, %s ou %s)", c.Env, EnvProd, EnvLab, EnvLocal)
	}

	if c.Listen == "" {
		add("listen: obrigatório")
	}
	if err := c.validateStorage(); err != nil {
		errs = append(errs, err)
	}
	if err := validateDatabaseURL(c.DatabaseURL); err != nil {
		add("database_url: %w", err)
	}
	for _, e := range []named[string]{{"netbox.url", c.NetBox.URL}, {"netdisco.url", c.Netdisco.URL}, {"librenms.url", c.LibreNMS.URL}} {
		name, u := e.name, e.v
		if err := validateHTTPURL(u); err != nil {
			add("%s: %w", name, err)
		}
	}
	for _, e := range []named[API]{{"netbox", c.NetBox.API}, {"netdisco", c.Netdisco.API}, {"librenms", c.LibreNMS.API}} {
		name, a := e.name, e.v
		if a.Concurrency < 1 || a.Concurrency > maxAPIConcurrency {
			add("%s.concurrency: deve estar entre 1 e %d (R12)", name, maxAPIConcurrency)
		}
		if a.Timeout <= 0 || a.Timeout > maxAPITimeout {
			add("%s.timeout: deve ser maior que zero e no máximo %s (R12)", name, maxAPITimeout)
		}
	}
	switch c.Netdisco.Auth {
	case NetdiscoAuthToken:
		if c.Secrets.NetdiscoToken.IsZero() {
			add("netdisco_token: obrigatório em secrets.yaml com netdisco.auth: %s", NetdiscoAuthToken)
		}
	case NetdiscoAuthLogin:
		if u := c.Secrets.NetdiscoUsername.Reveal(); strings.TrimSpace(u) == "" || strings.Contains(u, ":") {
			add("netdisco_username: obrigatório em secrets.yaml com netdisco.auth: %s, sem \":\"", NetdiscoAuthLogin)
		}
		if c.Secrets.NetdiscoPassword.IsZero() {
			add("netdisco_password: obrigatório em secrets.yaml com netdisco.auth: %s", NetdiscoAuthLogin)
		}
		cliUser, cliPass := c.Secrets.NetdiscoCLIUsername.Reveal(), c.Secrets.NetdiscoCLIPassword
		switch {
		case cliUser == "" && cliPass.IsZero():
		case cliUser == "" || strings.Contains(cliUser, ":"):
			add("netdisco_cli_username: obrigatório com netdisco_cli_password, sem \":\"")
		case cliPass.IsZero():
			add("netdisco_cli_password: obrigatório com netdisco_cli_username")
		case cliUser == c.Secrets.NetdiscoUsername.Reveal():
			add("netdisco_cli_username: deve ser outro usuário que netdisco_username (um login pode invalidar a chave do outro)")
		}
	default:
		add("netdisco.auth: %q inválido (%s ou %s)", c.Netdisco.Auth, NetdiscoAuthToken, NetdiscoAuthLogin)
	}
	c.Netdisco.DeviceAuth.validate(add)
	if c.NetBox.ServiceUsername == "" {
		add("netbox.service_username: obrigatório (usado para ignorar os próprios webhooks, R6)")
	}
	for i, s := range c.NetBox.WebhookSources {
		if _, ok := ParseSubnet(s); !ok {
			add("netbox.webhook_sources[%d]: %q inválido (IP ou sub-rede, ex.: 10.0.0.5 ou 10.0.0.0/24)", i, s)
		}
	}
	for i, s := range c.TrustedProxies {
		if _, ok := ParseSubnet(s); !ok {
			add("trusted_proxies[%d]: %q inválido (IP ou sub-rede, ex.: 127.0.0.1)", i, s)
		}
	}

	for _, e := range []named[model.Mode]{{"modes.import", c.Modes.Import}, {"modes.provision", c.Modes.Provision}, {"modes.approve_pending", c.Modes.ApprovePending}, {"modes.reconcile", c.Modes.Reconcile}} {
		name, m := e.name, e.v
		if err := m.Validate(); err != nil {
			add("%s: %w", name, err)
		}
	}

	if c.Provision.RemovalGrace < minRemovalGrace {
		add("provision.removal_grace: %s é menor que o mínimo de %s (R8)", c.Provision.RemovalGrace, minRemovalGrace)
	}
	if c.Provision.Concurrency < 1 || c.Provision.Concurrency > maxProvisionConcurrency {
		add("provision.concurrency: deve estar entre 1 e %d (R12)", maxProvisionConcurrency)
	}
	if c.Reconcile.JobTimeout <= 0 || c.Reconcile.JobTimeout > maxReconcileJobTimeout {
		add("reconcile.job_timeout: deve ser maior que zero e no máximo %s (R12)", maxReconcileJobTimeout)
	}
	if c.Reconcile.LinkAbsenceGrace < minLinkAbsenceGrace {
		add("reconcile.link_absence_grace: %s inválido (pelo menos %s)", c.Reconcile.LinkAbsenceGrace, minLinkAbsenceGrace)
	}
	if c.Provision.RetryMax < minRetryMax || c.Provision.RetryMax > maxRetryMax {
		add("provision.retry_max: deve estar entre %s e %s (R12)", minRetryMax, maxRetryMax)
	}
	if c.Provision.JobTimeout <= 0 || c.Provision.JobTimeout > maxProvisionJobTimeout {
		add("provision.job_timeout: deve ser maior que zero e no máximo %s (R12)", maxProvisionJobTimeout)
	}
	// O ambiente local pode ler o Netdisco e o LibreNMS de produção, mas
	// nunca gravar neles: lá, provisionar de fato só contra os fakes.
	if c.Env == EnvLocal && c.Modes.Provision == model.Apply && (!isLocalFake(c.Netdisco.URL) || !isLocalFake(c.LibreNMS.URL)) {
		add("modes.provision: apply com env: local só contra os fakes locais (netdisco.url e librenms.url em http://fakes:...)")
	}

	for _, e := range []named[time.Duration]{{"schedules.reconcile", c.Schedules.Reconcile}, {"schedules.collect_routeros", c.Schedules.CollectRouterOS}, {"schedules.collect_huawei", c.Schedules.CollectHuawei}, {"schedules.collect_zte", c.Schedules.CollectZTE}} {
		name, d := e.name, e.v
		if d < minSchedule {
			add("%s: %s é menor que o mínimo de %s (R12)", name, d, minSchedule)
		}
	}
	if _, err := time.Parse("15:04", c.Schedules.DailySummary); err != nil {
		add("schedules.daily_summary: %q inválido, use HH:MM", c.Schedules.DailySummary)
	}

	if c.Concurrency.Collectors < 1 {
		add("concurrency.collectors: deve ser pelo menos 1 (R12)")
	}
	if c.Concurrency.PerDeviceTimeout <= 0 {
		add("concurrency.per_device_timeout: deve ser maior que zero (R12)")
	}

	switch c.Telegram.Mode {
	case TelegramLog:
	case TelegramSend:
		if c.Telegram.ChatID == "" {
			add("telegram.chat_id: obrigatório com telegram.mode: send")
		}
		if c.Secrets.TelegramBotToken.IsZero() {
			add("telegram_bot_token: obrigatório em secrets.yaml com telegram.mode: send")
		}
	default:
		add("telegram.mode: %q inválido (%s ou %s)", c.Telegram.Mode, TelegramSend, TelegramLog)
	}

	if c.Portal.BaseURL != "" {
		if err := validateHTTPURL(c.Portal.BaseURL); err != nil {
			add("portal.base_url: %w", err)
		}
	}
	if c.Portal.OutputDir == "" {
		add("portal.output_dir: obrigatório")
	}
	for i, s := range c.Portal.Sources {
		if _, ok := ParseSubnet(s); !ok {
			add("portal.sources[%d]: %q inválido (IP ou sub-rede, ex.: 10.0.0.5 ou 10.0.0.0/24)", i, s)
		}
	}
	switch c.Portal.Auth.Mode {
	case PortalAuthProxy:
		if strings.TrimSpace(c.Portal.Auth.UserHeader) == "" {
			add("portal.auth.user_header: obrigatório com portal.auth.mode: %s", PortalAuthProxy)
		}
	case PortalAuthBasic:
		if len(c.Secrets.PortalUsers) == 0 {
			add("portal_users: pelo menos um usuário em secrets.yaml com portal.auth.mode: %s (palantir secret set-user <nome>)", PortalAuthBasic)
		}
		for _, a := range c.Portal.Auth.ApproverUsers {
			if _, ok := c.Secrets.PortalUsers[strings.TrimSpace(a)]; !ok && len(c.Secrets.PortalUsers) > 0 {
				add("portal.auth.approver_users: %q não está em portal_users (o nome diferencia maiúsculas)", a)
			}
		}
	default:
		add("portal.auth.mode: %q inválido (%s ou %s)", c.Portal.Auth.Mode, PortalAuthProxy, PortalAuthBasic)
	}
	if c.Portal.Auth.DevUser != "" && c.Env != EnvLocal {
		add("portal.auth.dev_user: só com env: %s (sem proxy, qualquer um seria esse usuário)", EnvLocal)
	}
	if c.Import.OutputDir == "" {
		add("import.output_dir: obrigatório")
	}
	if c.Import.RetentionRuns < 1 || c.Import.RetentionRuns > math.MaxInt32 {
		add("import.retention_runs: %d inválido (pelo menos 1)", c.Import.RetentionRuns)
	}
	errs = append(errs, c.Import.compile()...)
	seenOrigin := map[model.VLANOrigin]bool{}
	declared := c.VLANPath.Declared()
	for i, o := range c.VLANPath.Origins {
		if o.VLAN < 1 || o.VLAN > 4094 {
			add("vlanpath.origins[%d].vlan: %d inválido (1 a 4094)", i, o.VLAN)
		}
		if strings.TrimSpace(o.Device) == "" {
			add("vlanpath.origins[%d].device: obrigatório (nome do device como na visão)", i)
		}
		if k := strings.TrimSpace(o.Kind); k != "" && !slices.Contains(declaredKinds, model.OriginKind(k)) {
			add("vlanpath.origins[%d].kind: %q inválido (pppoe, dhcp ou declarada; gateway é sempre observado)", i, k)
		}
		if o.VLAN >= 1 && o.VLAN <= 4094 {
			if seenOrigin[declared[i]] {
				add("vlanpath.origins[%d]: repetida", i)
			}
			seenOrigin[declared[i]] = true
		}
	}

	errs = append(errs, c.Secrets.validate()...)
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errors.Join(errs...)
}

// named dá ordem fixa às validações, para que as mensagens de erro saiam
// sempre na mesma ordem.
type named[T any] struct {
	name string
	v    T
}

func (s *Secrets) validate() []error {
	var errs []error
	for _, e := range []named[Secret]{{"netbox_token", s.NetBoxToken}, {"netbox_webhook_secret", s.NetBoxWebhookSecret}, {"librenms_token", s.LibreNMSToken}} {
		name, v := e.name, e.v
		if v.IsZero() {
			errs = append(errs, fmt.Errorf("%s: obrigatório em secrets.yaml", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.CredentialProfiles)) {
		errs = append(errs, s.CredentialProfiles[name].validate(name)...)
	}
	for _, name := range slices.Sorted(maps.Keys(s.PortalUsers)) {
		if err := ValidPortalUser(name); err != nil {
			errs = append(errs, fmt.Errorf("portal_users: %w", err))
			continue
		}
		// Só o formato: a mensagem nunca cita o hash (R10).
		if _, err := bcrypt.Cost([]byte(s.PortalUsers[name].Reveal())); err != nil {
			errs = append(errs, fmt.Errorf("portal_users.%s: não é um hash bcrypt (grave com palantir secret set-user %s)", name, name))
		}
	}
	return errs
}

func portalUserRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_'
}

// maxPortalUser é o maior nome de usuário do portal.
const maxPortalUser = 64

// ValidPortalUser confere o nome de um usuário do portal: letras, números,
// ponto, hífen e sublinhado (o login Basic separa usuário e senha por ":").
func ValidPortalUser(name string) error {
	if name == "" || len(name) > maxPortalUser {
		return fmt.Errorf("nome de usuário vazio ou com mais de %d caracteres", maxPortalUser)
	}
	if strings.IndexFunc(name, func(r rune) bool { return !portalUserRune(r) }) >= 0 {
		return fmt.Errorf("usuário %q: use só letras, números, ponto, hífen e sublinhado", name)
	}
	return nil
}

func (p CredentialProfile) validate(name string) []error {
	var errs []error
	add := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("credential_profiles.%s.%s", name, fmt.Sprintf(format, a...)))
	}
	if p.SNMP == nil && p.RouterOS == nil && p.SSH == nil && p.Telnet == nil {
		add("perfil sem nenhuma credencial (snmp, routeros, ssh ou telnet)")
	}
	if p.SNMP != nil {
		if p.SNMP.Version != "v2c" {
			add("snmp.version: %q não suportada (use v2c)", p.SNMP.Version)
		}
		if p.SNMP.Community.IsZero() {
			add("snmp.community: obrigatória")
		}
	}
	if p.RouterOS != nil {
		if p.RouterOS.User == "" || p.RouterOS.Password.IsZero() {
			add("routeros: user e password obrigatórios")
		}
		if p.RouterOS.Transport != "api-ssl" && p.RouterOS.Transport != "rest" {
			add("routeros.transport: %q inválido (api-ssl ou rest)", p.RouterOS.Transport)
		}
	}
	if p.SSH != nil && (p.SSH.User == "" || p.SSH.Password.IsZero()) {
		add("ssh: user e password obrigatórios")
	}
	if p.Telnet != nil && (p.Telnet.User == "" || p.Telnet.Password.IsZero()) {
		add("telnet: user e password obrigatórios")
	}
	return errs
}

// validateDatabaseURL exige URL postgres sem senha. A senha do banco vem de
// PGPASSWORD ou ~/.pgpass, nunca do config.yaml (R10).
func validateDatabaseURL(raw string) error {
	if raw == "" {
		return errors.New("obrigatório")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("URL inválida")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return errors.New("use o esquema postgres://")
	}
	if _, has := u.User.Password(); has || u.Query().Has("password") {
		return errors.New("não coloque senha na URL; use PGPASSWORD ou ~/.pgpass")
	}
	return nil
}

// isLocalFake informa se a URL é a dos fakes do ambiente Docker local.
func isLocalFake(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() == "fakes"
}

func validateHTTPURL(raw string) error {
	if raw == "" {
		return errors.New("obrigatório")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("use uma URL http:// ou https:// completa")
	}
	if u.User != nil {
		return errors.New("não coloque usuário ou senha na URL")
	}
	return nil
}
