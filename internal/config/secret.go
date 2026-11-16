package config

import (
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"
)

// redacted é o texto exibido no lugar de qualquer segredo.
const redacted = "[REDIGIDO]"

// Secret guarda um valor sensível (token, senha, comunidade SNMP) e nunca o
// revela ao ser formatado, logado ou serializado (R10). O único acesso ao
// valor é Reveal, usado apenas no ponto em que a credencial é enviada.
//
// O valor fica dentro de uma closure: mesmo um Secret guardado em campo não
// exportado de outra struct, que o fmt não consegue formatar pelos métodos,
// aparece só como endereço de função, com qualquer verbo.
type Secret struct {
	get func() string
}

// NewSecret cria um Secret a partir do valor em texto.
func NewSecret(v string) Secret {
	if v == "" {
		return Secret{}
	}
	return Secret{get: func() string { return v }}
}

// Reveal devolve o valor real. Use só para entregar a credencial ao cliente
// que a envia; nunca para log, erro, banco ou resposta HTTP.
func (s Secret) Reveal() string {
	if s.get == nil {
		return ""
	}
	return s.get()
}

// IsZero informa se o segredo está vazio.
func (s Secret) IsZero() bool { return s.get == nil }

// String implementa fmt.Stringer.
func (s Secret) String() string { return redacted }

// GoString implementa fmt.GoStringer (%#v).
func (s Secret) GoString() string { return redacted }

// Format implementa fmt.Formatter e cobre todos os verbos (%v, %s, %q, %x...).
func (s Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// LogValue implementa slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON implementa json.Marshaler.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText implementa encoding.TextMarshaler.
func (s Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// MarshalYAML implementa yaml.Marshaler.
func (s Secret) MarshalYAML() (any, error) { return redacted, nil }

// secretError é o erro de leitura de um segredo. Carrega só a linha e uma
// mensagem fixa, nunca o valor lido (R10).
type secretError struct {
	line int
	msg  string
}

func (e *secretError) Error() string { return fmt.Sprintf("linha %d: %s", e.line, e.msg) }

// UnmarshalYAML aceita apenas texto. A mensagem de erro nunca inclui o valor.
func (s *Secret) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return &secretError{line: n.Line, msg: "segredo deve ser texto"}
	}
	var v string
	if err := n.Decode(&v); err != nil {
		return &secretError{line: n.Line, msg: "segredo inválido"}
	}
	*s = NewSecret(v)
	return nil
}

// SecretKeys devolve as chaves de primeiro nível do secrets.yaml que guardam
// um texto (tokens, usuários e senhas), na ordem da struct Secrets. Os
// perfis de credencial, aninhados, ficam de fora. Usada por palantir secret.
func SecretKeys() []string {
	t := reflect.TypeFor[Secrets]()
	var keys []string
	for f := range t.Fields() {
		if f.Type != reflect.TypeFor[Secret]() && f.Type.Kind() != reflect.String {
			continue
		}
		if name, _, _ := strings.Cut(f.Tag.Get("yaml"), ","); name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	return keys
}
