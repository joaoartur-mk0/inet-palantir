package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Onde ficam as configurações sem segredo e os segredos (config_storage,
// ADR 0009).
const (
	// StorageFile lê tudo de config.yaml e secrets.yaml (padrão).
	StorageFile = "file"
	// StorageDatabase lê os grupos de SettingKeys da tabela settings e os
	// segredos, cifrados, da tabela secrets; o config.yaml fica só com o
	// necessário para subir.
	StorageDatabase = "database"
)

// settingGroups são os grupos de configuração sem segredo que, com
// config_storage: database, valem do banco. Os demais (env, listen,
// database_url, trusted_proxies, URLs das ferramentas, portal e
// collectors) ficam sempre no config.yaml: são o necessário para subir, a
// URL anda junto do token e a coleta direta pede habilitação fora do
// portal (R13).
var settingGroups = []string{"concurrency", "import", "modes", "provision", "reconcile", "schedules", "telegram", "vlanpath"}

// SettingKeys devolve os grupos guardados no banco, em ordem alfabética.
func SettingKeys() []string { return slices.Clone(settingGroups) }

// IsSettingKey informa se key é um grupo guardado no banco.
func IsSettingKey(key string) bool { return slices.Contains(settingGroups, key) }

// group devolve o ponteiro do grupo key em c e o seu valor padrão.
func (c *Config) group(key string) (ptr any, reset func(), ok bool) {
	d := Defaults()
	switch key {
	case "concurrency":
		return &c.Concurrency, func() { c.Concurrency = d.Concurrency }, true
	case "import":
		return &c.Import, func() { c.Import = d.Import }, true
	case "modes":
		return &c.Modes, func() { c.Modes = d.Modes }, true
	case "provision":
		return &c.Provision, func() { c.Provision = d.Provision }, true
	case "reconcile":
		return &c.Reconcile, func() { c.Reconcile = d.Reconcile }, true
	case "schedules":
		return &c.Schedules, func() { c.Schedules = d.Schedules }, true
	case "telegram":
		return &c.Telegram, func() { c.Telegram = d.Telegram }, true
	case "vlanpath":
		return &c.VLANPath, func() { c.VLANPath = d.VLANPath }, true
	}
	return nil, nil, false
}

// SettingYAML devolve o grupo key de c como trecho YAML, no formato que
// ApplySetting lê.
func (c *Config) SettingYAML(key string) (string, error) {
	ptr, _, ok := c.group(key)
	if !ok {
		return "", fmt.Errorf("configuração %q desconhecida", key)
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(ptr); err != nil {
		return "", fmt.Errorf("configuração %s: %w", key, err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("configuração %s: %w", key, err)
	}
	return b.String(), nil
}

// ApplySetting troca o grupo key de c pelo trecho YAML text. O grupo volta
// ao padrão antes da leitura: um campo ausente no trecho vale o padrão, não
// o que estava no arquivo. Campos desconhecidos são erro, como no
// config.yaml. Não valida o resto: chame Validate depois.
func (c *Config) ApplySetting(key, text string) error {
	ptr, reset, ok := c.group(key)
	if !ok {
		return fmt.Errorf("configuração %q desconhecida", key)
	}
	reset()
	if err := decodeStrict([]byte(text), ptr); err != nil {
		return fmt.Errorf("configuração %s: %w", key, err)
	}
	return nil
}

// LoadFiles lê config.yaml e, se secretsPath não for vazio, secrets.yaml,
// com as mesmas regras de Load, mas sem validar: com config_storage:
// database, os grupos do banco e os segredos ainda vão ser aplicados. Devolve
// também os grupos de SettingKeys presentes no config.yaml.
func LoadFiles(configPath, secretsPath string) (*Config, []string, error) {
	cfg := Defaults()
	raw, err := os.ReadFile(configPath) // #nosec G304 -- caminho informado pelo operador (--config)
	if err != nil {
		return nil, nil, fmt.Errorf("ler configuração: %w", err)
	}
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, nil, fmt.Errorf("configuração %s: %w", configPath, err)
	}
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &top); err != nil {
		return nil, nil, fmt.Errorf("configuração %s: %w", configPath, err)
	}
	var keys []string
	for _, k := range settingGroups {
		if _, ok := top[k]; ok {
			keys = append(keys, k)
		}
	}
	if secretsPath != "" {
		if err := cfg.LoadSecretsFile(secretsPath); err != nil {
			return nil, nil, err
		}
	}
	return &cfg, keys, nil
}

// LoadSecretsFile lê o secrets.yaml (permissão 0600) para c.Secrets.
func (c *Config) LoadSecretsFile(path string) error {
	raw, err := ReadSecretsFile(path)
	if err != nil {
		return err
	}
	return c.SetSecretsYAML(raw, path)
}

// ReadSecretsFile lê o conteúdo do secrets.yaml, que precisa ter permissão
// 0600 ou mais restrita.
func ReadSecretsFile(path string) ([]byte, error) {
	if err := checkSecretsPermission(path); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- caminho informado pelo operador (--secrets), permissão conferida acima
	if err != nil {
		return nil, fmt.Errorf("ler segredos: %w", err)
	}
	return raw, nil
}

// SetSecretsYAML troca c.Secrets pelo documento raw (o conteúdo de um
// secrets.yaml). origin só aparece nas mensagens de erro, que nunca citam
// valores (R10).
func (c *Config) SetSecretsYAML(raw []byte, origin string) error {
	var s Secrets
	if err := decodeStrict(raw, &s); err != nil {
		return fmt.Errorf("segredos %s: %w", origin, sanitizeYAMLError(err))
	}
	s.NetdiscoUsername = NewSecret(strings.TrimSpace(s.NetdiscoUsername.Reveal()))
	s.NetdiscoCLIUsername = NewSecret(strings.TrimSpace(s.NetdiscoCLIUsername.Reveal()))
	c.Secrets = s
	return nil
}

// validateStorage confere config_storage.
func (c *Config) validateStorage() error {
	switch c.Storage {
	case StorageFile, StorageDatabase:
		return nil
	default:
		return errors.New("config_storage: use file ou database")
	}
}

// ValidateDatabaseURL confere só database_url, antes de conectar para ler
// o que fica no banco.
func (c *Config) ValidateDatabaseURL() error {
	if err := validateDatabaseURL(c.DatabaseURL); err != nil {
		return fmt.Errorf("configuração inválida: database_url: %w", err)
	}
	return nil
}

// SettingRestart diz o que de um grupo só vale ao reiniciar o serve: all
// quando é o grupo inteiro (agendas, concorrência dos coletores, Telegram),
// ou os campos que só são lidos na subida. Vazio: tudo vale no ciclo
// seguinte (M4.10).
func SettingRestart(key string) (all bool, fields []string) {
	switch key {
	case "concurrency", "schedules", "telegram":
		return true, nil
	case "provision":
		return false, []string{"concurrency", "job_timeout"}
	case "reconcile":
		return false, []string{"job_timeout"}
	}
	return false, nil
}
