package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"text/tabwriter"

	"go.yaml.in/yaml/v3"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// runSecret gerencia o secrets.yaml sem editar o arquivo à mão:
//
//	palantir secret list
//	palantir secret set <chave> [<chave>...]
//	palantir secret set-user <nome>
//
// O valor é pedido sem eco no terminal ou lido da entrada padrão (uma linha
// por chave); nunca vem de flag ou argumento, que ficariam no histórico e
// no ps, e nunca é impresso (R10).
func runSecret(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("secret", stdout)
	fs.Usage = func() { secretUsage(stdout) }
	var cf configFlags
	cf.register(fs)
	pos, err := parseWithPositionals(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 || pos[0] == "help" {
		if len(pos) > 0 {
			secretUsage(stdout)
			return flag.ErrHelp
		}
		return usageError{errors.New("use palantir secret list ou palantir secret set <chave>")}
	}
	action, pos := pos[0], pos[1:]
	switch action {
	case "list":
		if len(pos) > 0 {
			return usageError{fmt.Errorf("argumento inesperado %q", pos[0])}
		}
		return secretList(ctx, cf, stdout)
	case "set":
		if len(pos) == 0 {
			return usageError{errors.New("informe a chave: palantir secret set <chave> [<chave>...]")}
		}
		return secretSet(ctx, cf, pos, stdout)
	case "set-user":
		return secretSetUser(ctx, cf, pos, stdout)
	case "init-key":
		if len(pos) > 0 {
			return usageError{fmt.Errorf("argumento inesperado %q", pos[0])}
		}
		return secretInitKey(cf, stdout)
	case "rotate-key":
		if len(pos) > 0 {
			return usageError{fmt.Errorf("argumento inesperado %q", pos[0])}
		}
		return secretRotateKey(ctx, cf, stdout)
	default:
		return usageError{fmt.Errorf("ação %q desconhecida (list, set, set-user, init-key ou rotate-key)", action)}
	}
}

func secretUsage(w io.Writer) {
	fmt.Fprintf(w, "Uso:\n  palantir secret list [--config arquivo] [--secrets arquivo]\n  palantir secret set <chave> [<chave>...] [--config arquivo] [--secrets arquivo]\n  palantir secret set-user <nome> [--config arquivo] [--secrets arquivo]   usuário do portal (portal.auth.mode: basic)\n  palantir secret init-key [--master-key arquivo]   cria a chave mestra (config_storage: database); nunca sobrescreve\n  palantir secret rotate-key [--config arquivo] [--master-key arquivo]   recifra os segredos do banco com uma chave nova\n\nCom config_storage: database, os segredos ficam no banco, cifrados com a chave mestra (ADR 0009).\nChaves que dependem uma da outra (netdisco_username e netdisco_password) vão juntas.\nChaves: %s\n",
		strings.Join(config.SecretKeys(), ", "))
}

// parseWithPositionals lê as flags antes e depois dos argumentos soltos
// (set <chave> --secrets x e set --secrets x <chave> valem igual).
func parseWithPositionals(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos, tail []string
	// Depois de "--", tudo é argumento solto, como no pacote flag.
	if i := slices.Index(args, "--"); i >= 0 {
		args, tail = args[:i], args[i+1:]
	}
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, usageError{err}
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return append(pos, tail...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// readSecretsFile lê o secrets.yaml e devolve o texto e o mapa de primeiro
// nível, para regravar sem perder comentários nem as chaves que o comando
// não conhece.
func readSecretsFile(path string) ([]byte, *yaml.Node, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- caminho do secrets.yaml escolhido pelo operador
	if err != nil {
		return nil, nil, fmt.Errorf("ler segredos: %w (crie com palantir setup)", err)
	}
	m, err := secretsMap(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("segredos %s: %w", path, err)
	}
	return raw, m, nil
}

// secretsMap decodifica o texto do secrets.yaml e devolve o mapa de
// primeiro nível (vazio, para arquivo vazio).
func secretsMap(raw []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		// Sem a mensagem do parser: ela pode citar um trecho do arquivo (R10).
		return nil, errors.New("YAML inválido")
	}
	if doc.Kind == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("o primeiro nível precisa ser um mapa de chaves")
	}
	return doc.Content[0], nil
}

// secretList mostra, para cada chave, se está definida. Nunca o valor.
func secretList(ctx context.Context, cf configFlags, stdout io.Writer) error {
	b, closeFn, err := cf.backend(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	raw, err := b.read(ctx)
	if err != nil {
		return err
	}
	m, err := secretsMap(raw)
	if err != nil {
		return fmt.Errorf("segredos: %w", err)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, k := range config.SecretKeys() {
		fmt.Fprintf(tw, "%s\t%s\n", k, secretState(m, k))
	}
	if v := mapValue(m, "credential_profiles"); v != nil && v.Kind == yaml.MappingNode {
		var names []string
		for i := 0; i+1 < len(v.Content); i += 2 {
			names = append(names, v.Content[i].Value)
		}
		fmt.Fprintf(tw, "credential_profiles\t%s\n", strings.Join(names, ", "))
	}
	if v := mapValue(m, portalUsersKey); v != nil && v.Kind == yaml.MappingNode {
		var names []string
		for i := 0; i+1 < len(v.Content); i += 2 {
			names = append(names, v.Content[i].Value)
		}
		fmt.Fprintf(tw, "%s\t%s\n", portalUsersKey, strings.Join(names, ", "))
	}
	return tw.Flush()
}

// secretState diz se a chave está definida, vazia ou ausente. Nunca o valor.
func secretState(m *yaml.Node, key string) string {
	v := mapValue(m, key)
	switch {
	case v == nil:
		return "ausente"
	case v.Kind == yaml.ScalarNode && strings.TrimSpace(v.Value) != "" && v.Tag != "!!null":
		return "definida"
	}
	return "vazia"
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// secretSet troca o valor das chaves: grava num temporário, valida uma vez
// com o mesmo carregador do serviço (config.Load) e só então substitui o
// arquivo, mantendo dono, grupo e permissão 0600. Várias chaves numa
// chamada valem para as que só fazem sentido juntas (usuário e senha).
func secretSet(ctx context.Context, cf configFlags, keys []string, stdout io.Writer) error {
	for i, key := range keys {
		if !slices.Contains(config.SecretKeys(), key) {
			return usageError{fmt.Errorf("chave %q desconhecida; use uma de: %s", key, strings.Join(config.SecretKeys(), ", "))}
		}
		if slices.Contains(keys[:i], key) {
			return usageError{fmt.Errorf("chave %q repetida", key)}
		}
	}
	if _, err := os.Stat(cf.config); err != nil {
		return fmt.Errorf("configuração %s: %w (informe --config; ela valida o valor novo)", cf.config, err)
	}
	b, closeFn, err := cf.backend(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := b.read(ctx) // confere o armazenamento antes de pedir os valores
	if err != nil {
		return err
	}
	in := bufio.NewReader(setupIO.in)
	for _, key := range keys {
		value, err := readSecretValue(key, in, stdout)
		if err != nil {
			return err
		}
		if out, err = updateSecretText(out, key, value); err != nil {
			return err
		}
	}

	if err := b.write(ctx, out, ""); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s gravado em %s.\n", strings.Join(keys, ", "), b.where())
	fmt.Fprintln(stdout, "Reinicie o serviço para o palantir serve usar o valor novo (no LXC: systemctl restart inet-palantir).")
	return nil
}

// commitSecrets grava out no lugar do secrets.yaml path (já resolvido) só
// se a configuração inteira validar com ele (config.Load), mantendo dono,
// grupo e permissão 0600.
func commitSecrets(cfgPath, path string, out []byte) error {
	tmp, err := writeTemp(path, out, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if _, err := config.Load(cfgPath, tmp); err != nil {
		return fmt.Errorf("nada foi gravado; a validação de %s com %s alterado falhou: %s", cfgPath, path, strings.ReplaceAll(err.Error(), tmp, path))
	}
	return commitTemp(tmp, path)
}

// updateSecretText devolve raw com key valendo value, mudando só a linha
// da chave (ver setSecretLine) e conferindo que nada mais mudou.
func updateSecretText(raw []byte, key, value string) ([]byte, error) {
	m, err := secretsMap(raw)
	if err != nil {
		return nil, fmt.Errorf("segredos: %w", err)
	}

	out, err := setSecretLine(raw, m, key, value)
	if err != nil {
		return nil, err
	}
	if !onlyKeyChanged(raw, out, key, &value) {
		return nil, fmt.Errorf("%s: não foi possível trocar só esta chave; ajuste o arquivo à mão", key)
	}
	return out, nil
}

// removeSecretText tira a linha de key, se existir e estiver numa linha só.
func removeSecretText(raw []byte, key string) ([]byte, error) {
	m, err := secretsMap(raw)
	if err != nil {
		return nil, fmt.Errorf("segredos: %w", err)
	}
	k, _, err := keyLine(m, key)
	if err != nil || k == nil {
		return raw, err
	}
	lines := bytes.Split(raw, []byte("\n"))
	out := bytes.Join(slices.Delete(lines, k.Line-1, k.Line), []byte("\n"))
	if !onlyKeyChanged(raw, out, key, nil) {
		return nil, fmt.Errorf("%s: não foi possível remover só esta chave; ajuste o arquivo à mão", key)
	}
	return out, nil
}

// keyLine acha key no mapa de primeiro nível e confere que ela está numa
// linha só, na coluna 1, com valor simples: o único formato que set e
// remove editam por linha. Chave ausente devolve nil, nil, nil.
func keyLine(m *yaml.Node, key string) (k, v *yaml.Node, err error) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v = m.Content[i], m.Content[i+1]
		if k.Value != key {
			continue
		}
		if v.Kind != yaml.ScalarNode || v.Line != k.Line || k.Column != 1 || v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			return nil, nil, fmt.Errorf("%s: valor em formato que o comando não edita; ajuste o arquivo à mão", key)
		}
		return k, v, nil
	}
	return nil, nil, nil
}

// setSecretLine troca só a linha da chave no texto original, para que o
// resto do arquivo (comentários, alinhamento, perfis) fique igual. Chave
// ausente é acrescentada no fim. Valor em várias linhas ou em bloco não é
// editado: o operador ajusta à mão.
func setSecretLine(raw []byte, m *yaml.Node, key, value string) ([]byte, error) {
	entry := key + ": " + q(value)
	k, v, err := keyLine(m, key)
	if err != nil {
		return nil, err
	}
	if k != nil {
		lines := bytes.Split(raw, []byte("\n"))
		if v.LineComment != "" {
			entry += " " + v.LineComment
		}
		lines[k.Line-1] = []byte(entry)
		return bytes.Join(lines, []byte("\n")), nil
	}
	out := bytes.TrimRight(raw, "\n")
	if len(out) > 0 {
		out = append(out, '\n')
	}
	return append(out, entry+"\n"...), nil
}

// onlyKeyChanged confere, relendo os dois textos, que a edição mudou só o
// valor de key: igual a *value, ou ausente com value nil (chave removida).
func onlyKeyChanged(before, after []byte, key string, value *string) bool {
	var a, b map[string]any
	if yaml.Unmarshal(before, &a) != nil || yaml.Unmarshal(after, &b) != nil {
		return false
	}
	if b == nil {
		b = map[string]any{}
	}
	got, present := b[key]
	if value == nil && present || value != nil && got != *value {
		return false
	}
	delete(a, key)
	delete(b, key)
	return reflect.DeepEqual(a, b)
}

// readSecretValue pede o valor sem eco no terminal ou lê a próxima linha
// da entrada padrão (printf '%s\n' ... | palantir secret set <chave>),
// normalizado por normalizeSecret.
func readSecretValue(key string, in *bufio.Reader, stdout io.Writer) (string, error) {
	var v string
	if setupIO.isTTY() {
		s, err := setupIO.noEchoFn("Valor de "+key+" (não aparece na tela): ", stdout)
		if err != nil {
			return "", err
		}
		v = s
	} else {
		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("ler o valor: %w", err)
		}
		v = line
	}
	v = normalizeSecret(key, v)
	if v == "" {
		return "", fmt.Errorf("%s: valor vazio, nada foi gravado", key)
	}
	return v, nil
}

// normalizeSecret tira a quebra de linha do valor digitado. Tokens e
// usuários perdem também os espaços das pontas (um token colado com espaço
// seria recusado pela ferramenta); senhas ficam como digitadas, porque
// podem começar ou terminar com espaço. Valor só com espaços vira vazio.
func normalizeSecret(key, v string) string {
	v = strings.TrimRight(v, "\r\n")
	if strings.TrimSpace(v) == "" {
		return ""
	}
	if strings.HasSuffix(key, "_password") {
		return v
	}
	return strings.TrimSpace(v)
}
