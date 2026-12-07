package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
)

// profilesKey é o mapa de perfis no secrets.yaml.
const profilesKey = "credential_profiles"

// maxProfileName limita o nome do perfil, que vai para o custom field
// credential_profile do NetBox.
const maxProfileName = 64

var _ portal.ProfileStore = (*fileSecrets)(nil)

// Profiles lista os perfis do secrets.yaml com os blocos que cada um tem:
// usuário, versão e transporte, nunca a senha nem a comunidade (R10).
func (f *fileSecrets) Profiles(ctx context.Context) ([]portal.Profile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, _, err := readSecretsFile(resolveTarget(f.secrets))
	if err != nil {
		return nil, err
	}
	var s struct {
		Profiles map[string]config.CredentialProfile `yaml:"credential_profiles"`
	}
	if err := yaml.Unmarshal(raw, &s); err != nil {
		// Sem a mensagem do parser: ela pode citar um trecho do arquivo (R10).
		return nil, errors.New("segredos: credential_profiles em formato inválido")
	}
	out := make([]portal.Profile, 0, len(s.Profiles))
	for _, name := range slices.Sorted(maps.Keys(s.Profiles)) {
		out = append(out, profileView(name, s.Profiles[name]))
	}
	return out, nil
}

func profileView(name string, p config.CredentialProfile) portal.Profile {
	v := portal.Profile{Name: name}
	if p.SNMP != nil {
		v.SNMP = &portal.ProfileBlock{Option: p.SNMP.Version}
	}
	if p.SSH != nil {
		v.SSH = &portal.ProfileBlock{User: p.SSH.User}
	}
	if p.Telnet != nil {
		v.Telnet = &portal.ProfileBlock{User: p.Telnet.User}
	}
	if p.RouterOS != nil {
		v.RouterOS = &portal.ProfileBlock{User: p.RouterOS.User, Option: p.RouterOS.Transport}
	}
	return v
}

// SetProfile cria ou troca um perfil no secrets.yaml. Senha ou comunidade
// em branco mantém o valor atual do bloco. O arquivo inteiro é validado
// (config.Load) antes de gravar, como no palantir secret set.
func (f *fileSecrets) SetProfile(ctx context.Context, in portal.ProfileInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	path := resolveTarget(f.secrets)
	raw, _, err := readSecretsFile(path)
	if err != nil {
		return err
	}
	out, err := updateProfileText(raw, in)
	if err != nil {
		return err
	}
	return commitSecrets(f.config, path, out)
}

// validProfileName aceita letras minúsculas, números, ponto, hífen e
// sublinhado, como os slugs do NetBox.
func validProfileName(name string) error {
	switch {
	case name == "":
		return errors.New("informe o nome do perfil")
	case len(name) > maxProfileName:
		return fmt.Errorf("nome do perfil com mais de %d caracteres", maxProfileName)
	case strings.IndexFunc(name, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_'
	}) >= 0:
		return errors.New("nome do perfil: use só letras minúsculas, números, ponto, hífen e sublinhado")
	}
	return nil
}

// updateProfileText devolve raw com o perfil in.Name criado ou trocado.
// O documento é regravado a partir da árvore do YAML, que mantém os
// comentários e as chaves desconhecidas; antes de devolver, confere que
// nada além desse perfil mudou.
func updateProfileText(raw []byte, in portal.ProfileInput) ([]byte, error) {
	if err := validProfileName(in.Name); err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("segredos: YAML inválido")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("segredos: o primeiro nível precisa ser um mapa de chaves")
	}
	root := doc.Content[0]
	profiles := mapValue(root, profilesKey)
	if profiles == nil {
		profiles = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: profilesKey}, profiles)
	}
	if profiles.Kind == yaml.ScalarNode && profiles.Tag == "!!null" {
		// "credential_profiles:" sem nenhum perfil: vira um mapa, com os
		// comentários da chave.
		profiles.Kind, profiles.Tag, profiles.Value, profiles.Style = yaml.MappingNode, "!!map", "", 0
	}
	if profiles.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s em formato que o portal não edita; ajuste o arquivo à mão", profilesKey)
	}
	idx := -1
	var cur config.CredentialProfile
	for i := 0; i+1 < len(profiles.Content); i += 2 {
		if profiles.Content[i].Value == in.Name {
			idx = i + 1
			if err := profiles.Content[idx].Decode(&cur); err != nil {
				return nil, fmt.Errorf("perfil %s em formato que o portal não edita; ajuste o arquivo à mão", in.Name)
			}
			break
		}
	}
	next, err := mergeProfile(cur, in)
	if err != nil {
		return nil, err
	}
	node := profileNode(next)
	if idx >= 0 {
		node.HeadComment, node.LineComment, node.FootComment = profiles.Content[idx].HeadComment, profiles.Content[idx].LineComment, profiles.Content[idx].FootComment
		profiles.Content[idx] = node
	} else {
		profiles.Content = append(profiles.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: in.Name}, node)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, errors.New("segredos: falha ao regravar o YAML")
	}
	if err := enc.Close(); err != nil {
		return nil, errors.New("segredos: falha ao regravar o YAML")
	}
	out := buf.Bytes()
	if !onlyProfileChanged(raw, out, in.Name) {
		return nil, fmt.Errorf("perfil %s: não foi possível trocar só este perfil; ajuste o arquivo à mão", in.Name)
	}
	return out, nil
}

// mergeProfile monta o perfil novo a partir do formulário. Bloco ausente
// em in sai do perfil; senha ou comunidade em branco mantém a atual.
func mergeProfile(cur config.CredentialProfile, in portal.ProfileInput) (config.CredentialProfile, error) {
	var next config.CredentialProfile
	var errs []error
	keep := func(block, what, typed string, current config.Secret) config.Secret {
		if typed != "" {
			return config.NewSecret(typed)
		}
		if current.IsZero() {
			errs = append(errs, fmt.Errorf("%s: informe a %s", block, what))
		}
		return current
	}
	login := func(block string, b *portal.BlockInput) string {
		user := strings.TrimSpace(b.User)
		if user == "" {
			errs = append(errs, fmt.Errorf("%s: informe o usuário", block))
		}
		return user
	}
	if b := in.SNMP; b != nil {
		var c config.Secret
		if cur.SNMP != nil {
			c = cur.SNMP.Community
		}
		version := b.Option
		if version == "" {
			version = "v2c"
		}
		next.SNMP = &config.SNMPCredential{Version: version, Community: keep("snmp", "comunidade", b.Secret, c)}
	}
	if b := in.SSH; b != nil {
		var c config.Secret
		if cur.SSH != nil {
			c = cur.SSH.Password
		}
		user := login("ssh", b)
		next.SSH = &config.SSHCredential{User: user, Password: keep("ssh", "senha", b.Secret, c)}
	}
	if b := in.Telnet; b != nil {
		var c config.Secret
		if cur.Telnet != nil {
			c = cur.Telnet.Password
		}
		user := login("telnet", b)
		next.Telnet = &config.TelnetCredential{User: user, Password: keep("telnet", "senha", b.Secret, c)}
	}
	if b := in.RouterOS; b != nil {
		var c config.Secret
		if cur.RouterOS != nil {
			c = cur.RouterOS.Password
		}
		transport := b.Option
		if transport == "" {
			transport = "api-ssl"
		}
		user := login("routeros", b)
		next.RouterOS = &config.RouterOSCredential{User: user, Password: keep("routeros", "senha", b.Secret, c), Transport: transport}
	}
	if next.SNMP == nil && next.SSH == nil && next.Telnet == nil && next.RouterOS == nil {
		errs = append(errs, errors.New("o perfil precisa de pelo menos uma forma de conexão (SNMP, SSH, Telnet ou RouterOS)"))
	}
	return next, errors.Join(errs...)
}

// profileNode escreve o perfil como no exemplo do secrets.yaml: um bloco
// por linha, em estilo fluxo ({ ... }), com os segredos entre aspas.
func profileNode(p config.CredentialProfile) *yaml.Node {
	str := func(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }
	secret := func(s config.Secret) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s.Reveal(), Style: yaml.DoubleQuotedStyle}
	}
	flow := func(kv ...*yaml.Node) *yaml.Node {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, Content: kv}
	}
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	add := func(key string, v *yaml.Node) { n.Content = append(n.Content, str(key), v) }
	if p.SNMP != nil {
		add("snmp", flow(str("version"), str(p.SNMP.Version), str("community"), secret(p.SNMP.Community)))
	}
	if p.RouterOS != nil {
		add("routeros", flow(str("user"), str(p.RouterOS.User), str("password"), secret(p.RouterOS.Password), str("transport"), str(p.RouterOS.Transport)))
	}
	if p.SSH != nil {
		add("ssh", flow(str("user"), str(p.SSH.User), str("password"), secret(p.SSH.Password)))
	}
	if p.Telnet != nil {
		add("telnet", flow(str("user"), str(p.Telnet.User), str("password"), secret(p.Telnet.Password)))
	}
	return n
}

// onlyProfileChanged confere, relendo os dois textos, que só o perfil name
// mudou (ou apareceu).
func onlyProfileChanged(before, after []byte, name string) bool {
	var a, b map[string]any
	if yaml.Unmarshal(before, &a) != nil || yaml.Unmarshal(after, &b) != nil || b == nil {
		return false
	}
	pb, ok := b[profilesKey].(map[string]any)
	if !ok || pb[name] == nil {
		return false
	}
	delete(pb, name)
	if pa, ok := a[profilesKey].(map[string]any); ok {
		delete(pa, name)
		if len(pa) == 0 {
			delete(a, profilesKey)
		}
	} else if v, ok := a[profilesKey]; ok && v == nil {
		delete(a, profilesKey) // "credential_profiles:" sem perfil
	}
	if len(pb) == 0 {
		delete(b, profilesKey)
	}
	return reflect.DeepEqual(a, b)
}
