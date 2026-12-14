package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"

	"go.yaml.in/yaml/v3"
	"golang.org/x/crypto/bcrypt"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// portalUsersKey é a chave dos usuários do portal no secrets.yaml.
const portalUsersKey = "portal_users"

// portalHashCost é o custo do bcrypt das senhas do portal.
const portalHashCost = 12

// minPortalPassword é a menor senha aceita.
const minPortalPassword = 8

// secretSetUser cria ou troca um usuário do portal (portal.auth.mode:
// basic): pede a senha sem eco (duas vezes, num terminal) ou lê a próxima
// linha da entrada padrão, grava só o hash bcrypt em portal_users e valida
// o arquivo inteiro antes de substituí-lo. A senha nunca é impressa (R10).
func secretSetUser(ctx context.Context, cf configFlags, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return usageError{errors.New("informe um usuário: palantir secret set-user <nome>")}
	}
	name := args[0]
	if err := config.ValidPortalUser(name); err != nil {
		return usageError{err}
	}
	b, closeFn, err := cf.backend(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	raw, err := b.read(ctx)
	if err != nil {
		return err
	}
	pw, err := readPortalPassword(name, stdout)
	if err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), portalHashCost)
	if err != nil {
		return fmt.Errorf("gerar o hash da senha: %w", err)
	}
	out, err := setPortalUserText(raw, name, string(hash))
	if err != nil {
		return err
	}
	if err := b.write(ctx, out, ""); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Usuário %s do portal gravado em %s (só o hash da senha).\n", name, b.where())
	fmt.Fprintln(stdout, "Vale com portal.auth.mode: basic; reinicie o serviço para usar (no LXC: systemctl restart inet-palantir).")
	return nil
}

// readPortalPassword lê a senha: num terminal, sem eco e confirmada; fora
// dele, a próxima linha da entrada padrão. Como as demais senhas, fica como
// digitada (normalizeSecret só tira a quebra de linha).
func readPortalPassword(name string, stdout io.Writer) (string, error) {
	key := "portal_password"
	var pw string
	if setupIO.isTTY() {
		a, err := setupIO.noEchoFn("Senha de "+name+" (não aparece na tela): ", stdout)
		if err != nil {
			return "", err
		}
		b, err := setupIO.noEchoFn("Repita a senha: ", stdout)
		if err != nil {
			return "", err
		}
		if a != b {
			return "", errors.New("as senhas não conferem, nada foi gravado")
		}
		pw = normalizeSecret(key, a)
	} else {
		line, err := bufio.NewReader(setupIO.in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("ler a senha: %w", err)
		}
		pw = normalizeSecret(key, line)
	}
	switch {
	case len(pw) < minPortalPassword:
		return "", fmt.Errorf("senha com menos de %d caracteres, nada foi gravado", minPortalPassword)
	case len(pw) > 72:
		return "", errors.New("senha com mais de 72 bytes (limite do bcrypt), nada foi gravado")
	}
	return pw, nil
}

// setPortalUserText devolve raw com portal_users.<name> valendo hash,
// mudando só a linha do usuário (ou acrescentando uma), para comentários e
// as outras chaves ficarem iguais. portal_users em formato que não seja um
// mapa em bloco é recusado: o operador ajusta à mão.
func setPortalUserText(raw []byte, name, hash string) ([]byte, error) {
	m, err := secretsMap(raw)
	if err != nil {
		return nil, fmt.Errorf("segredos: %w", err)
	}
	lines := bytes.Split(raw, []byte("\n"))
	entry := func(indent int) []byte {
		return []byte(fmt.Sprintf("%*s%s: %s", indent, "", name, q(hash)))
	}
	var out []byte
	switch k, users := keyNode(m, portalUsersKey); {
	case k == nil:
		out = bytes.TrimRight(raw, "\n")
		if len(out) > 0 {
			out = append(out, '\n')
		}
		out = append(out, portalUsersKey+":\n"...)
		out = append(append(out, entry(2)...), '\n')
	case users.Kind == yaml.ScalarNode && (users.Tag == "!!null" || users.Value == "") && users.Line == k.Line && k.Column == 1:
		// "portal_users:" sem valor: a entrada vem logo abaixo.
		lines = slices.Insert(lines, k.Line, entry(2))
		out = bytes.Join(lines, []byte("\n"))
	case users.Kind != yaml.MappingNode || users.Style&yaml.FlowStyle != 0 || k.Column != 1:
		return nil, fmt.Errorf("%s em formato que o comando não edita; ajuste o arquivo à mão", portalUsersKey)
	default:
		indent := users.Content[0].Column - 1
		last := k.Line
		for i := 0; i+1 < len(users.Content); i += 2 {
			uk, uv := users.Content[i], users.Content[i+1]
			if uk.Value == name {
				if uv.Kind != yaml.ScalarNode || uv.Line != uk.Line {
					return nil, fmt.Errorf("%s.%s em formato que o comando não edita; ajuste o arquivo à mão", portalUsersKey, name)
				}
				lines[uk.Line-1] = entry(uk.Column - 1)
				return checkPortalUser(raw, bytes.Join(lines, []byte("\n")), name, hash)
			}
			last = max(last, uv.Line)
		}
		lines = slices.Insert(lines, last, entry(indent))
		out = bytes.Join(lines, []byte("\n"))
	}
	return checkPortalUser(raw, out, name, hash)
}

// keyNode acha a chave e o valor de primeiro nível.
func keyNode(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

// checkPortalUser confere, relendo os dois textos, que só
// portal_users.<name> mudou.
func checkPortalUser(before, after []byte, name, hash string) ([]byte, error) {
	var a, b map[string]any
	if yaml.Unmarshal(before, &a) != nil || yaml.Unmarshal(after, &b) != nil {
		return nil, fmt.Errorf("%s: não foi possível gravar só este usuário; ajuste o arquivo à mão", portalUsersKey)
	}
	if a == nil {
		a = map[string]any{}
	}
	users := func(m map[string]any) map[string]any {
		u, _ := m[portalUsersKey].(map[string]any)
		out := map[string]any{}
		maps.Copy(out, u)
		return out
	}
	ua, ub := users(a), users(b)
	if ub[name] != hash {
		return nil, fmt.Errorf("%s: não foi possível gravar só este usuário; ajuste o arquivo à mão", portalUsersKey)
	}
	delete(ua, name)
	delete(ub, name)
	delete(a, portalUsersKey)
	delete(b, portalUsersKey)
	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(ua, ub) {
		return nil, fmt.Errorf("%s: não foi possível gravar só este usuário; ajuste o arquivo à mão", portalUsersKey)
	}
	return after, nil
}
