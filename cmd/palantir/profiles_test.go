package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
)

const segredosComPerfis = `# segredos do palantir
netbox_token: "tok-nb" # token de serviço
credential_profiles:   # referenciados pelo custom field
  padrao-rb:
    snmp: { version: v2c, community: "com-rb" }
    routeros: { user: palantir, password: "ros-rb", transport: api-ssl }
  # perfil das OLTs
  padrao-zte:
    ssh: { user: palantir, password: "ssh-zte" }
`

func perfis(t *testing.T, raw []byte) map[string]config.CredentialProfile {
	t.Helper()
	var s struct {
		P map[string]config.CredentialProfile `yaml:"credential_profiles"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &s))
	return s.P
}

func TestPerfilNovoMantemComentariosEOutrasChaves(t *testing.T) {
	out, err := updateProfileText([]byte(segredosComPerfis), portal.ProfileInput{
		Name:   "olt-nova",
		SNMP:   &portal.BlockInput{Secret: "com-nova"},
		Telnet: &portal.BlockInput{User: " leitura ", Secret: "tel-nova"},
	})
	require.NoError(t, err)
	txt := string(out)
	for _, c := range []string{"# segredos do palantir", "# token de serviço", "# perfil das OLTs", "# referenciados pelo custom field"} {
		assert.Contains(t, txt, c)
	}
	p := perfis(t, out)
	require.Contains(t, p, "olt-nova")
	n := p["olt-nova"]
	require.NotNil(t, n.SNMP)
	assert.Equal(t, "v2c", n.SNMP.Version, "versão padrão")
	assert.Equal(t, "com-nova", n.SNMP.Community.Reveal())
	require.NotNil(t, n.Telnet)
	assert.Equal(t, "leitura", n.Telnet.User)
	assert.Equal(t, "tel-nova", n.Telnet.Password.Reveal())
	assert.Nil(t, n.SSH)
	assert.Equal(t, "ros-rb", p["padrao-rb"].RouterOS.Password.Reveal(), "outros perfis intactos")
	assert.Contains(t, txt, `netbox_token: "tok-nb"`)
}

func TestPerfilEditadoComSenhaEmBrancoMantemAAtual(t *testing.T) {
	out, err := updateProfileText([]byte(segredosComPerfis), portal.ProfileInput{
		Name:     "padrao-rb",
		SNMP:     &portal.BlockInput{Option: "v2c"},                                     // comunidade mantida
		RouterOS: &portal.BlockInput{User: "outro", Option: "rest", Secret: "ros-nova"}, // trocada
		SSH:      nil,
	})
	require.NoError(t, err)
	p := perfis(t, out)["padrao-rb"]
	assert.Equal(t, "com-rb", p.SNMP.Community.Reveal())
	assert.Equal(t, "outro", p.RouterOS.User)
	assert.Equal(t, "rest", p.RouterOS.Transport)
	assert.Equal(t, "ros-nova", p.RouterOS.Password.Reveal())

	// Bloco desmarcado sai do perfil.
	out, err = updateProfileText(out, portal.ProfileInput{Name: "padrao-rb", SNMP: &portal.BlockInput{}})
	require.NoError(t, err)
	p = perfis(t, out)["padrao-rb"]
	assert.Nil(t, p.RouterOS)
	assert.Equal(t, "com-rb", p.SNMP.Community.Reveal())
}

func TestPerfilRecusaFormularioInvalido(t *testing.T) {
	cases := map[string]struct {
		in   portal.ProfileInput
		erro string
	}{
		"sem nome":       {portal.ProfileInput{SNMP: &portal.BlockInput{Secret: "x"}}, "informe o nome"},
		"nome inválido":  {portal.ProfileInput{Name: "Perfil RB", SNMP: &portal.BlockInput{Secret: "x"}}, "letras minúsculas"},
		"sem bloco":      {portal.ProfileInput{Name: "vazio"}, "pelo menos uma forma de conexão"},
		"novo sem senha": {portal.ProfileInput{Name: "novo", SSH: &portal.BlockInput{User: "u"}}, "ssh: informe a senha"},
		"sem usuário":    {portal.ProfileInput{Name: "novo", Telnet: &portal.BlockInput{Secret: "segredo-telnet"}}, "telnet: informe o usuário"},
	}
	for nome, c := range cases {
		t.Run(nome, func(t *testing.T) {
			_, err := updateProfileText([]byte(segredosComPerfis), c.in)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.erro)
			assert.NotContains(t, err.Error(), "segredo-telnet")
		})
	}
}

func TestPerfilCriaOMapaQuandoFalta(t *testing.T) {
	out, err := updateProfileText([]byte("netbox_token: \"x\"\n"), portal.ProfileInput{Name: "p", SNMP: &portal.BlockInput{Secret: "c"}})
	require.NoError(t, err)
	assert.Equal(t, "c", perfis(t, out)["p"].SNMP.Community.Reveal())
}

func TestPerfilComMapaVazioNoArquivo(t *testing.T) {
	raw := []byte("netbox_token: \"x\"\ncredential_profiles: # perfis do NOC\n#  antigo:\n#    snmp: { version: v2c }\n")
	out, err := updateProfileText(raw, portal.ProfileInput{Name: "p", SSH: &portal.BlockInput{User: "u", Secret: "s"}})
	require.NoError(t, err)
	assert.Equal(t, "u", perfis(t, out)["p"].SSH.User)
	assert.Contains(t, string(out), "# perfis do NOC")
}

func TestR10_PerfilGravadoValidaAntesENaoVaza(t *testing.T) {
	cfgPath, secPath := arquivosSecret(t)
	fs := &fileSecrets{config: cfgPath, secrets: secPath}

	require.NoError(t, fs.SetProfile(t.Context(), portal.ProfileInput{
		Name: "olt", Telnet: &portal.BlockInput{User: "leitura", Secret: "senha-telnet-xyz"}}))
	list, err := fs.Profiles(t.Context())
	require.NoError(t, err)
	var olt *portal.Profile
	for i := range list {
		if list[i].Name == "olt" {
			olt = &list[i]
		}
	}
	require.NotNil(t, olt)
	require.NotNil(t, olt.Telnet)
	assert.Equal(t, "leitura", olt.Telnet.User)
	assert.NotContains(t, olt.Telnet.Option+olt.Telnet.User, "senha-telnet-xyz")
	info, err := os.Stat(secPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// RouterOS com transporte inválido: a validação do config.Load recusa e
	// nada é gravado.
	before, err := os.ReadFile(secPath)
	require.NoError(t, err)
	err = fs.SetProfile(t.Context(), portal.ProfileInput{
		Name: "ros", RouterOS: &portal.BlockInput{User: "u", Option: "telnet", Secret: "senha-ros-xyz"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nada foi gravado")
	assert.NotContains(t, err.Error(), "senha-ros-xyz")
	after, err := os.ReadFile(secPath)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}
