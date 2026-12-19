package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
	"golang.org/x/crypto/bcrypt"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// sentinela é o valor de segredo procurado em toda saída dos testes de R10.
const sentinela = "s3gr3d0-que-nao-pode-vazar"

const configMinima = `
env: local
database_url: "postgres://palantir@localhost/palantir"
netbox: { url: "http://netbox:8080", service_username: palantir }
netdisco: { url: "http://fakes:9000" }
librenms: { url: "http://fakes:9001" }
`

const segredosMinimos = `
netbox_token: "` + sentinela + `-nb"
netbox_webhook_secret: "` + sentinela + `-wh"
netdisco_token: "` + sentinela + `-nd"
librenms_token: "` + sentinela + `-lnms"
credential_profiles:
  padrao-rb:
    snmp: { version: v2c, community: "` + sentinela + `-snmp" }
    routeros: { user: palantir, password: "` + sentinela + `-ros", transport: api-ssl }
`

func escrever(t *testing.T, dir, nome, conteudo string, perm os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, nome)
	require.NoError(t, os.WriteFile(p, []byte(conteudo), perm))
	require.NoError(t, os.Chmod(p, perm))
	return p
}

func carregar(t *testing.T, cfg, segredos string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	return Load(
		escrever(t, dir, "config.yaml", cfg, 0o644),
		escrever(t, dir, "secrets.yaml", segredos, 0o600),
	)
}

func TestLoadConfigMinimaAplicaPadroes(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:8080", cfg.Listen)
	assert.Equal(t, model.DryRun, cfg.Modes.Import)
	assert.Equal(t, model.DryRun, cfg.Modes.Provision)
	assert.Equal(t, model.DryRun, cfg.Modes.ApprovePending)
	assert.Equal(t, 2*time.Minute, cfg.Schedules.Reconcile, "reconcile a cada 2 minutos (decisão de 2026-11-30)")
	assert.Equal(t, model.DryRun, cfg.Modes.Reconcile, "reconcile simula por padrão (ADR 0004)")
	assert.Equal(t, 10*time.Minute, cfg.Reconcile.JobTimeout, "prazo do ciclo agendado (R12)")
	assert.Equal(t, "X-Forwarded-User", cfg.Portal.Auth.UserHeader, "Caddy repassa o usuário do basic_auth")
	assert.Equal(t, 6*time.Hour, cfg.Schedules.CollectZTE)
	assert.Equal(t, 8, cfg.Concurrency.Collectors)
	assert.Equal(t, 60*time.Second, cfg.Concurrency.PerDeviceTimeout)
	assert.Equal(t, TelegramLog, cfg.Telegram.Mode)
	assert.Equal(t, sentinela+"-nb", cfg.Secrets.NetBoxToken.Reveal())
	assert.Equal(t, sentinela+"-ros", cfg.Secrets.CredentialProfiles["padrao-rb"].RouterOS.Password.Reveal())
}

func TestLoadExemplosDoRepositorio(t *testing.T) {
	dir := t.TempDir()
	cfgRaw, err := os.ReadFile("../../deploy/config.example.yaml")
	require.NoError(t, err)
	secRaw, err := os.ReadFile("../../deploy/secrets.example.yaml")
	require.NoError(t, err)

	cfg, err := Load(
		escrever(t, dir, "config.yaml", string(cfgRaw), 0o644),
		escrever(t, dir, "secrets.yaml", string(secRaw), 0o600),
	)
	require.NoError(t, err)
	assert.Equal(t, model.Apply, cfg.Modes.ApprovePending)
	assert.Len(t, cfg.Secrets.CredentialProfiles, 4)
}

func TestR13_ConfigVaziaDesligaColetaDireta(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)

	for _, m := range []CollectMethod{CollectAPI, CollectSSH, CollectOff} {
		assert.False(t, cfg.Collectors.Allows(m, "POP-CENTRO"), "método %s", m)
	}
}

func TestR13_ColetaDiretaExigeChaveGeralEMetodo(t *testing.T) {
	casos := []struct {
		nome   string
		c      Collectors
		metodo CollectMethod
		site   string
		quer   bool
	}{
		{"chave geral desligada", Collectors{RouterOSAPI: true, SSH: true}, CollectAPI, "A", false},
		{"método api desligado", Collectors{Enabled: true, SSH: true}, CollectAPI, "A", false},
		{"método ssh desligado", Collectors{Enabled: true, RouterOSAPI: true}, CollectSSH, "A", false},
		{"device com off", Collectors{Enabled: true, RouterOSAPI: true, SSH: true}, CollectOff, "A", false},
		{"método desconhecido", Collectors{Enabled: true, RouterOSAPI: true, SSH: true}, "telnet", "A", false},
		{"site fora da lista", Collectors{Enabled: true, SSH: true, AllowedSites: []string{"B"}}, CollectSSH, "A", false},
		{"api habilitada", Collectors{Enabled: true, RouterOSAPI: true}, CollectAPI, "A", true},
		{"ssh com site na lista", Collectors{Enabled: true, SSH: true, AllowedSites: []string{"A"}}, CollectSSH, "A", true},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			assert.Equal(t, c.quer, c.c.Allows(c.metodo, c.site))
		})
	}
}

func TestR10_SegredoNaoApareceEmFormatacao(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)

	type comCampoPrivado struct{ s Secret }
	alvos := []any{
		cfg.Secrets.NetBoxToken, &cfg.Secrets.NetBoxToken, cfg.Secrets, &cfg.Secrets, *cfg, cfg,
		comCampoPrivado{s: NewSecret(sentinela)},
	}
	for _, verbo := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X"} {
		for i, alvo := range alvos {
			out := fmt.Sprintf(verbo, alvo)
			assert.NotContains(t, out, sentinela, "verbo %s, alvo %d", verbo, i)
		}
	}
	assert.Equal(t, redacted, cfg.Secrets.NetBoxToken.String())
}

func TestR10_SegredoNaoApareceEmLog(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)

	var buf bytes.Buffer
	for _, h := range []slog.Handler{
		slog.NewJSONHandler(&buf, nil),
		slog.NewTextHandler(&buf, nil),
	} {
		log := slog.New(h)
		log.Info("teste", "token", cfg.Secrets.NetBoxToken, "segredos", cfg.Secrets, "config", cfg)
		log.Info("teste", slog.Any("perfil", cfg.Secrets.CredentialProfiles["padrao-rb"]))
	}
	assert.NotContains(t, buf.String(), sentinela)
	assert.Contains(t, buf.String(), redacted)
}

func TestR10_SegredoNaoApareceEmJSON(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)

	out, err := json.Marshal(cfg)
	require.NoError(t, err)
	assert.NotContains(t, string(out), sentinela)
}

func TestR10_SegredoNaoApareceEmErro(t *testing.T) {
	casos := map[string]string{
		"segredo em lugar de mapa":     "credential_profiles: \"" + sentinela + "\"\n",
		"segredo em lista":             "netbox_token: [\"" + sentinela + "\"]\n",
		"segredo em campo inteiro":     "credential_profiles:\n  x:\n    snmp: \"" + sentinela + "\"\n",
		"yaml quebrado perto do valor": "netbox_token: \"" + sentinela + "\n  : :\n",
	}
	for nome, segredos := range casos {
		t.Run(nome, func(t *testing.T) {
			_, err := carregar(t, configMinima, segredos)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), sentinela)
		})
	}

	t.Run("senha na database_url", func(t *testing.T) {
		cfg := "env: local\ndatabase_url: \"postgres://palantir:" + sentinela + "@db/palantir\"\n" +
			"netbox: { url: \"http://nb\", service_username: p }\nnetdisco: { url: \"http://nd\" }\nlibrenms: { url: \"http://l\" }\n"
		_, err := carregar(t, cfg, segredosMinimos)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "database_url")
		assert.NotContains(t, err.Error(), sentinela)
	})
}

func TestLoadRecusaSegredosComPermissaoAberta(t *testing.T) {
	dir := t.TempDir()
	_, err := Load(
		escrever(t, dir, "config.yaml", configMinima, 0o644),
		escrever(t, dir, "secrets.yaml", segredosMinimos, 0o644),
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "0600")
}

func TestLoadRecusaCampoDesconhecido(t *testing.T) {
	_, err := carregar(t, configMinima+"colectors:\n  enabled: true\n", segredosMinimos)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "colectors")
}

func TestProvisionarNoAmbienteLocalSoContraOsFakes(t *testing.T) {
	_, err := carregar(t, mesclar(configMinima, "env: local\nmodes: { provision: apply }\nnetdisco: { url: \"http://fakes:9000\" }\nlibrenms: { url: \"http://fakes:9001\" }\n"), segredosMinimos)
	require.NoError(t, err)
	_, err = carregar(t, mesclar(configMinima, "env: lab\nmodes: { provision: apply }\n"), segredosMinimos)
	require.NoError(t, err, "laboratório grava nas ferramentas de laboratório")
}

func TestWebhookSourcesEProxies(t *testing.T) {
	cfg, err := carregar(t, mesclar(configMinima, "netbox: { url: \"http://nb\", service_username: palantir, webhook_sources: [\"10.0.0.5\", \"2001:db8::/64\"] }\n"), segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.5", "2001:db8::/64"}, cfg.NetBox.WebhookSources)
	assert.Equal(t, []string{"127.0.0.1", "::1"}, cfg.TrustedProxies, "padrão: só o proxy reverso local")
	assert.Equal(t, 7*24*time.Hour, cfg.Provision.RemovalGrace, "carência padrão de 7 dias (R8)")
	assert.Equal(t, 30, cfg.Import.RetentionRuns, "retenção padrão das execuções da importação (ADR 0007)")
}

func TestValidate(t *testing.T) {
	casos := []struct {
		nome  string
		extra string
		erro  string
	}{
		{"env inválido", "env: teste\n", "env:"},
		{"modo inválido", "modes: { import: aplicar }\n", "modes.import"},
		{"horário do resumo inválido", "schedules: { daily_summary: \"8h\" }\n", "schedules.daily_summary"},
		{"telegram send sem chat", "telegram: { mode: send }\n", "telegram.chat_id"},
		{"telegram send sem token", "telegram: { mode: send, chat_id: \"-1\" }\n", "telegram_bot_token"},
		{"telegram modo inválido", "telegram: { mode: email }\n", "telegram.mode"},
		{"url sem esquema", "netdisco: { url: \"netdisco.local\" }\n", "netdisco.url"},
		{"url com usuário", "librenms: { url: \"https://u:p@librenms\" }\n", "librenms.url"},
		{"banco sem postgres", "database_url: \"mysql://db/x\"\n", "database_url"},
		{"sem usuário de serviço", "netbox: { url: \"http://nb\", service_username: \"\" }\n", "netbox.service_username"},
		{"origem do webhook inválida", "netbox: { url: \"http://nb\", service_username: palantir, webhook_sources: [\"netbox.local\"] }\n", "netbox.webhook_sources[0]"},
		{"carência curta demais", "provision: { removal_grace: 10m }\n", "provision.removal_grace"},
		{"provisionamento sem limite", "provision: { concurrency: 0 }\n", "provision.concurrency"},
		{"job sem prazo", "provision: { job_timeout: 0s }\n", "provision.job_timeout"},
		{"tentativas sem intervalo", "provision: { retry_max: 1m }\n", "provision.retry_max"},
		{"tentativas espaçadas demais", "provision: { retry_max: 48h }\n", "provision.retry_max"},
		{"reconcile sem prazo", "reconcile: { job_timeout: 0s }\n", "reconcile.job_timeout"},
		{"local gravando fora dos fakes", "env: local\nmodes: { provision: apply }\nnetdisco: { url: \"http://netdisco.producao\" }\nlibrenms: { url: \"http://fakes:9001\" }\n", "modes.provision"},
		{"proxy confiável inválido", "trusted_proxies: [\"10.0.0.0/33\"]\n", "trusted_proxies[0]"},
		{"origem do portal inválida", "portal: { output_dir: /tmp/p, sources: [\"noc\"] }\n", "portal.sources[0]"},
		{"usuário de teste fora do local", "env: prod\nportal: { output_dir: /tmp/p, auth: { dev_user: admin } }\n", "portal.auth.dev_user"},
		{"retenção da importação zero", "import: { output_dir: /tmp/x, retention_runs: 0 }\n", "import.retention_runs"},
		{"carência de conexão curta demais", "reconcile: { link_absence_grace: 10m }\n", "reconcile.link_absence_grace"},
		{"modo de autenticação inválido", "portal: { output_dir: /tmp/p, auth: { mode: ldap } }\n", "portal.auth.mode"},
		{"origem de VLAN com VID inválido", "vlanpath: { origins: [{ vlan: 4095, device: RB }] }\n", "vlanpath.origins[0].vlan"},
		{"origem de VLAN sem device", "vlanpath: { origins: [{ vlan: 10 }] }\n", "vlanpath.origins[0].device"},
		{"origem de VLAN com tipo gateway", "vlanpath: { origins: [{ vlan: 10, device: RB, kind: gateway }] }\n", "vlanpath.origins[0].kind"},
		{"origem de VLAN repetida", "vlanpath: { origins: [{ vlan: 10, device: RB }, { vlan: 10, device: RB }] }\n", "vlanpath.origins[1]: repetida"},
		{"origem de VLAN repetida com espaços e tipo padrão", "vlanpath: { origins: [{ vlan: 10, device: RB }, { vlan: 10, device: \" RB \", kind: declarada }] }\n", "vlanpath.origins[1]: repetida"},
		{"basic sem usuários", "portal: { output_dir: /tmp/p, auth: { mode: basic } }\n", "portal_users: pelo menos um usuário"},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			_, err := carregar(t, mesclar(configMinima, c.extra), segredosMinimos)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.erro)
		})
	}
}

func TestR12_ConfigRecusaCargaSemLimite(t *testing.T) {
	casos := []struct {
		nome  string
		extra string
		erro  string
	}{
		{"intervalo curto demais", "schedules: { reconcile: 10s }\n", "schedules.reconcile"},
		{"concorrência zero", "concurrency: { collectors: 0 }\n", "concurrency.collectors"},
		{"timeout zero", "concurrency: { per_device_timeout: 0s }\n", "concurrency.per_device_timeout"},
		{"coleta sem intervalo", "schedules: { collect_routeros: 0s }\n", "schedules.collect_routeros"},
		{"concorrência negativa", "concurrency: { collectors: -1 }\n", "concurrency.collectors"},
		{"api sem concorrência", "netdisco: { url: \"http://nd:5000\", concurrency: 0 }\n", "netdisco.concurrency"},
		{"api concorrência demais", "librenms: { url: \"http://lnms\", concurrency: 100 }\n", "librenms.concurrency"},
		{"api sem timeout", "netbox: { url: \"http://nb\", service_username: palantir, timeout: 0s }\n", "netbox.timeout"},
		{"api timeout longo", "netdisco: { url: \"http://nd:5000\", timeout: 1h }\n", "netdisco.timeout"},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			_, err := carregar(t, mesclar(configMinima, c.extra), segredosMinimos)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.erro)
			assert.Contains(t, err.Error(), "R12")
		})
	}
}

func TestErroDeSegredoInformaALinha(t *testing.T) {
	segredos := "netbox_token: \"x\"\nnetdisco_token:\n  chave: \"" + sentinela + "\"\n"
	_, err := carregar(t, configMinima, segredos)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "linha 3")
	assert.NotContains(t, err.Error(), sentinela)
}

func TestValidateSegredosObrigatoriosEPerfis(t *testing.T) {
	segredos := `
netbox_token: "x"
credential_profiles:
  vazio: {}
  snmp-v3:
    snmp: { version: v3, community: "x" }
  ros-sem-senha:
    routeros: { user: palantir, transport: telnet }
  ssh-sem-usuario:
    ssh: { password: "x" }
  telnet-sem-senha:
    telnet: { user: leitura }
`
	_, err := carregar(t, configMinima, segredos)
	require.Error(t, err)
	for _, esperado := range []string{
		"netbox_webhook_secret: obrigatório",
		"netdisco_token: obrigatório",
		"librenms_token: obrigatório",
		"credential_profiles.vazio.perfil sem nenhuma credencial",
		"credential_profiles.snmp-v3.snmp.version",
		"credential_profiles.ros-sem-senha.routeros: user e password",
		"credential_profiles.ros-sem-senha.routeros.transport",
		"credential_profiles.ssh-sem-usuario.ssh: user e password",
		"credential_profiles.telnet-sem-senha.telnet: user e password",
	} {
		assert.Contains(t, err.Error(), esperado)
	}
}

func TestPerfilSoComTelnetValida(t *testing.T) {
	segredos := segredosMinimos + `  so-telnet:
    telnet: { user: leitura, password: "x" }
`
	cfg, err := carregar(t, configMinima, segredos)
	require.NoError(t, err)
	p := cfg.Secrets.CredentialProfiles["so-telnet"]
	require.NotNil(t, p.Telnet)
	assert.Equal(t, "leitura", p.Telnet.User)
	assert.Equal(t, "x", p.Telnet.Password.Reveal())
}

func TestSecretVazio(t *testing.T) {
	var s Secret
	assert.True(t, s.IsZero())
	assert.Empty(t, s.Reveal())
	assert.True(t, NewSecret("").IsZero())
	assert.False(t, NewSecret("x").IsZero())
}

// mesclar sobrepõe as chaves de topo de extra às de base, porque o YAML
// estrito não aceita chave repetida.
func mesclar(base, extra string) string {
	var b, e map[string]any
	mustUnmarshal(base, &b)
	mustUnmarshal(extra, &e)
	for k, v := range e {
		bv, okB := b[k].(map[string]any)
		ev, okE := v.(map[string]any)
		if okB && okE {
			for kk, vv := range ev {
				bv[kk] = vv
			}
			continue
		}
		b[k] = v
	}
	out, err := yaml.Marshal(b)
	if err != nil {
		panic(err)
	}
	return string(out)
}

func mustUnmarshal(s string, out *map[string]any) {
	if err := yaml.Unmarshal([]byte(s), out); err != nil {
		panic(err)
	}
}

func TestR12_LimitesDeAPIComPadrao(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, API{Concurrency: 4, Timeout: 30 * time.Second}, cfg.NetBox.API)
	assert.Equal(t, API{Concurrency: 2, Timeout: 30 * time.Second}, cfg.Netdisco.API)
	assert.Equal(t, API{Concurrency: 2, Timeout: 30 * time.Second}, cfg.LibreNMS.API)

	cfg, err = carregar(t, mesclar(configMinima, "netdisco: { concurrency: 1, timeout: 10s }\n"), segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, API{Concurrency: 1, Timeout: 10 * time.Second}, cfg.Netdisco.API)
}

func TestErrosDeValidacaoEmOrdemEstavel(t *testing.T) {
	ruim := mesclar(configMinima, "netdisco: { concurrency: 0, timeout: 0s }\nlibrenms: { concurrency: 0 }\nnetbox: { url: \"x\" }\n")
	_, primeiro := carregar(t, ruim, segredosMinimos)
	require.Error(t, primeiro)
	for range 5 {
		_, err := carregar(t, ruim, segredosMinimos)
		require.Error(t, err)
		assert.Equal(t, primeiro.Error(), err.Error())
	}
}

func TestSegundoDocumentoYAMLERecusado(t *testing.T) {
	_, err := carregar(t, configMinima+"---\nconcurrency: { collectors: 2 }\n", segredosMinimos)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mais de um documento YAML")
}

func TestLoadDatabaseNaoExigeSegredos(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(configMinima), 0o600))
	db, err := LoadDatabase(path)
	require.NoError(t, err)
	assert.Equal(t, "postgres://palantir@localhost/palantir", db.DatabaseURL)
	assert.Equal(t, EnvLocal, db.Env)

	require.NoError(t, os.WriteFile(path, []byte("database_url: \"postgres://palantir:"+sentinela+"@db/palantir\"\n"), 0o600))
	_, err = LoadDatabase(path)
	require.Error(t, err, "senha na URL continua proibida (R10)")
	assert.NotContains(t, err.Error(), sentinela)

	require.NoError(t, os.WriteFile(path, []byte("database_url: \"postgres://palantir@db/palantir\"\ncampo_errado: 1\n"), 0o600))
	_, err = LoadDatabase(path)
	require.Error(t, err, "campo desconhecido continua recusado")
}

func TestNetdiscoAuthLogin(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, NetdiscoAuthToken, cfg.Netdisco.Auth, "padrão: chave fixa")

	login := mesclar(configMinima, "netdisco: { auth: login }\n")
	semToken := strings.Replace(segredosMinimos, `netdisco_token: "`+sentinela+`-nd"`, `netdisco_username: "palantir-leitura"
netdisco_password: "`+sentinela+`-ndpw"`, 1)
	cfg, err = carregar(t, login, semToken)
	require.NoError(t, err)
	assert.Equal(t, "palantir-leitura", cfg.Secrets.NetdiscoUsername.Reveal())
	assert.Equal(t, sentinela+"-ndpw", cfg.Secrets.NetdiscoPassword.Reveal())
	assert.NotContains(t, fmt.Sprintf("%+v", cfg), sentinela+"-ndpw", "senha redigida (R10)")

	_, err = carregar(t, configMinima, semToken)
	require.ErrorContains(t, err, "netdisco_token: obrigatório em secrets.yaml com netdisco.auth: token")
	_, err = carregar(t, login, segredosMinimos)
	require.ErrorContains(t, err, "netdisco_username: obrigatório")
	require.ErrorContains(t, err, "netdisco_password: obrigatório")
	_, err = carregar(t, login, strings.Replace(semToken, "palantir-leitura", "a:b", 1))
	require.ErrorContains(t, err, "netdisco_username")
	_, err = carregar(t, mesclar(configMinima, "netdisco: { auth: senha }\n"), segredosMinimos)
	require.ErrorContains(t, err, `netdisco.auth: "senha" inválido`)
}

func TestR8_CarenciaMinimaNaConfig(t *testing.T) {
	_, err := carregar(t, mesclar(configMinima, "provision: { removal_grace: 59m }\n"), segredosMinimos)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provision.removal_grace")
	_, err = carregar(t, mesclar(configMinima, "provision: { removal_grace: 1h }\n"), segredosMinimos)
	require.NoError(t, err)
}

func TestR12_ProvisionComLimiteEPrazo(t *testing.T) {
	for _, extra := range []string{"provision: { concurrency: 0 }\n", "provision: { concurrency: 33 }\n", "provision: { job_timeout: 0s }\n", "provision: { job_timeout: 31m }\n"} {
		_, err := carregar(t, mesclar(configMinima, extra), segredosMinimos)
		require.Error(t, err, extra)
	}
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, 4, cfg.Provision.Concurrency)
	assert.Equal(t, 5*time.Minute, cfg.Provision.JobTimeout)
}

func TestPortalModoBasicComUsuariosDoSecrets(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("senha-sentinela"), bcrypt.MinCost)
	require.NoError(t, err)
	seg := segredosMinimos + "portal_users:\n  noc: \"" + string(hash) + "\"\n"
	cfg, err := carregar(t, mesclar(configMinima, "portal: { output_dir: /tmp/p, auth: { mode: basic, approver_users: [noc] } }\n"), seg)
	require.NoError(t, err)
	assert.Equal(t, PortalAuthBasic, cfg.Portal.Auth.Mode)
	require.Contains(t, cfg.Secrets.PortalUsers, "noc")
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(cfg.Secrets.PortalUsers["noc"].Reveal()), []byte("senha-sentinela")))
	assert.NotContains(t, fmt.Sprintf("%v %+v", cfg.Secrets, cfg.Secrets), string(hash), "o hash não aparece formatado (R10)")
}

func TestPortalBasicRecusaApproverQueNaoExiste(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("senha-sentinela"), bcrypt.MinCost)
	require.NoError(t, err)
	seg := segredosMinimos + "portal_users:\n  noc: \"" + string(hash) + "\"\n"
	_, err = carregar(t, mesclar(configMinima, "portal: { output_dir: /tmp/p, auth: { mode: basic, approver_users: [Noc] } }\n"), seg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `portal.auth.approver_users: "Noc" não está em portal_users`)
}

func TestPortalModoPadraoEProxy(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, PortalAuthProxy, cfg.Portal.Auth.Mode)
}

func TestR10_HashInvalidoNoSecretsNaoApareceNoErro(t *testing.T) {
	seg := segredosMinimos + "portal_users:\n  noc: \"senha-em-texto-sentinela\"\n  \"nome errado\": \"x\"\n"
	_, err := carregar(t, mesclar(configMinima, "portal: { output_dir: /tmp/p, auth: { mode: basic } }\n"), seg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "portal_users.noc: não é um hash bcrypt")
	assert.Contains(t, err.Error(), "use só letras")
	assert.NotContains(t, err.Error(), "senha-em-texto-sentinela")
}

func TestValidPortalUser(t *testing.T) {
	assert.NoError(t, ValidPortalUser("noc.chefe-1_a"))
	for _, n := range []string{"", "a:b", "com espaço", strings.Repeat("x", 65), "joão"} {
		assert.Error(t, ValidPortalUser(n), n)
	}
}

func TestOrigensDeVLANDeclaradas(t *testing.T) {
	c, err := carregar(t, mesclar(configMinima, "vlanpath: { origins: [{ vlan: 100, device: \" RB-CENTRO-01 \", interface: bridge1, kind: pppoe }, { vlan: 200, device: SW }] }\n"), segredosMinimos)
	require.NoError(t, err)
	assert.Equal(t, []model.VLANOrigin{
		{VLAN: 100, Device: "RB-CENTRO-01", Interface: "bridge1", Kind: model.OriginPPPoE},
		{VLAN: 200, Device: "SW", Kind: model.OriginDeclarada},
	}, c.VLANPath.Declared())

	c, err = carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.Empty(t, c.VLANPath.Declared(), "sem origens por padrão")
}

func TestNetdiscoDeviceAuth(t *testing.T) {
	cfg, err := carregar(t, configMinima, segredosMinimos)
	require.NoError(t, err)
	assert.False(t, cfg.Netdisco.DeviceAuth.Enabled, "desligado por padrão (ADR 0011)")

	bloco := func(troca map[string]string) string {
		campos := map[string]string{"host": `"netdisco.inet.local"`, "user": "palantir", "file": "/home/netdisco/environments/deployment.yml",
			"key_file": "/etc/inet-palantir/netdisco_ssh_key", "known_hosts": "/etc/inet-palantir/netdisco_known_hosts"}
		maps.Copy(campos, troca)
		partes := []string{"enabled: true"}
		for _, k := range slices.Sorted(maps.Keys(campos)) {
			partes = append(partes, k+": "+campos[k])
		}
		return "netdisco: { device_auth: { " + strings.Join(partes, ", ") + " } }\n"
	}
	cfg, err = carregar(t, mesclar(configMinima, bloco(nil)), segredosMinimos)
	require.NoError(t, err)
	da := cfg.Netdisco.DeviceAuth
	assert.Equal(t, "netdisco-backend", da.Service)
	assert.Equal(t, "netdisco", da.FileOwner)
	assert.Equal(t, 30*time.Second, da.Timeout)
	assert.Equal(t, 10*time.Minute, da.RestartInterval)

	for _, c := range []struct{ campo, valor, erro string }{
		{"host", `""`, "device_auth.host"},
		{"host", `"nd:99999"`, "porta"},
		{"user", `"Root;rm"`, "device_auth.user"},
		{"file_owner", `"net disco"`, "device_auth.file_owner"},
		{"file", `"deployment.yml"`, "device_auth.file"},
		{"file", `"/home/nd/x y.yml"`, "device_auth.file"},
		{"file", `"/home/nd/../etc/passwd"`, "device_auth.file"},
		{"key_file", `"/etc/$(id)"`, "device_auth.key_file"},
		{"service", `"netdisco; reboot"`, "device_auth.service"},
		{"timeout", "6m", "device_auth.timeout"},
		{"restart_interval", "30s", "device_auth.restart_interval"},
	} {
		_, err := carregar(t, mesclar(configMinima, bloco(map[string]string{c.campo: c.valor})), segredosMinimos)
		require.ErrorContains(t, err, c.erro, c.campo+"="+c.valor)
	}
}
