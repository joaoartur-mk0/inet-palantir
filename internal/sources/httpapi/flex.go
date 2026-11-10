package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// O Netdisco e o LibreNMS devolvem o mesmo campo ora como número, ora como
// texto ("1" e 1, "0" e false) conforme a rota (docs/apis/*/respostas.md).
// Estes tipos aceitam todas as formas; null e vazio viram o valor zero.

// Int é um inteiro que aceita número, texto numérico, booleano ou null.
type Int int64

// UnmarshalJSON implementa json.Unmarshaler.
func (i *Int) UnmarshalJSON(b []byte) error {
	s, null, err := scalar(b)
	if err != nil || null || s == "" {
		*i = 0
		return err
	}
	switch s {
	case "true":
		*i = 1
		return nil
	case "false":
		*i = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil {
			return fmt.Errorf("inteiro inválido %q", s)
		}
		n = int64(f)
	}
	*i = Int(n)
	return nil
}

// Bool é um booleano que aceita true/false, 0/1 e as mesmas formas em texto.
type Bool bool

// UnmarshalJSON implementa json.Unmarshaler.
func (v *Bool) UnmarshalJSON(b []byte) error {
	s, null, err := scalar(b)
	if err != nil || null {
		*v = false
		return err
	}
	switch strings.ToLower(s) {
	case "1", "true", "yes", "on":
		*v = true
	case "", "0", "false", "no", "off":
		*v = false
	default:
		return fmt.Errorf("booleano inválido %q", s)
	}
	return nil
}

// Str é um texto que aceita também número ou null.
type Str string

// UnmarshalJSON implementa json.Unmarshaler.
func (v *Str) UnmarshalJSON(b []byte) error {
	s, _, err := scalar(b)
	*v = Str(s)
	return err
}

// scalar devolve o valor de um escalar JSON como texto.
func scalar(b []byte) (s string, null bool, err error) {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.Equal(b, []byte("null")):
		return "", true, nil
	case len(b) > 0 && b[0] == '"':
		err = json.Unmarshal(b, &s)
		return strings.TrimSpace(s), false, err
	case len(b) > 0 && (b[0] == '{' || b[0] == '['):
		return "", false, fmt.Errorf("esperado escalar, veio %c", b[0])
	}
	return string(b), false, nil
}
