// Package netdiscoauth mantém o bloco do Palantir no device_auth do
// deployment.yml do Netdisco 2 (M4.18, ADR 0011): uma entrada por device do
// cadastro, com a community SNMP dele, entre os marcadores "# BEGIN
// palantir" e "# END palantir". O resto do arquivo não é tocado.
package netdiscoauth

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// Entry é a credencial SNMP de um device do cadastro (ID é o id do
// cadastro, que dá o tag palantir-<id>).
type Entry struct {
	ID        int64
	IP        netip.Addr
	Community config.Secret
}

// Tag é o tag da entrada do device no device_auth.
func Tag(id int64) string { return "palantir-" + strconv.FormatInt(id, 10) }

// Changes é o que muda no bloco, sem nenhuma community (R10): cada item é
// "tag (IP)".
type Changes struct {
	Added, Removed, Changed []string
	// Touched são os cadastros cuja entrada entra ou muda: só valem para
	// o Netdisco depois do reinício.
	Touched []int64
}

// Any diz se o bloco muda.
func (c Changes) Any() bool { return len(c.Added)+len(c.Removed)+len(c.Changed) > 0 }

func (c Changes) String() string {
	if !c.Any() {
		return "nada muda"
	}
	var parts []string
	for _, p := range []struct {
		what  string
		items []string
	}{{"entram", c.Added}, {"saem", c.Removed}, {"mudam", c.Changed}} {
		if len(p.items) > 0 {
			parts = append(parts, p.what+": "+strings.Join(p.items, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// ErrBlock é o arquivo que o Palantir não grava: YAML inválido, device_auth
// num formato que não é uma lista em bloco, ou marcadores quebrados.
var ErrBlock = errors.New("deployment.yml do netdisco")

const (
	beginMarker  = "# BEGIN palantir"
	endMarker    = "# END palantir"
	beginLine    = beginMarker + " (gerado pelo Palantir; não edite entre os marcadores)"
	maxCommunity = 256
)

var (
	keyLine   = regexp.MustCompile(`^device_auth:\s*(#.*)?$`)
	keyInline = regexp.MustCompile(`^device_auth:\s*\S`)
	tagRe     = regexp.MustCompile(`^palantir-([0-9]+)$`)
)

func blockErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBlock, fmt.Sprintf(format, a...))
}

// Render devolve o arquivo com o bloco do Palantir trocado pelas entradas
// (ordenadas pelo id) e o que mudou. O arquivo resultante é conferido antes
// de voltar: YAML válido, device_auth uma lista e o bloco com exatamente as
// entradas pedidas. Nenhum erro contém community (R10).
func Render(file []byte, entries []Entry) ([]byte, Changes, error) {
	entries = slices.Clone(entries)
	slices.SortFunc(entries, func(a, b Entry) int { return cmp.Compare(a.ID, b.ID) })
	for i, e := range entries {
		if i > 0 && entries[i-1].ID == e.ID {
			return nil, Changes{}, fmt.Errorf("netdisco device_auth: cadastro #%d repetido", e.ID)
		}
		if !e.IP.IsValid() {
			return nil, Changes{}, fmt.Errorf("netdisco device_auth: cadastro #%d sem IP", e.ID)
		}
		if err := checkCommunity(e.Community.Reveal()); err != nil {
			return nil, Changes{}, fmt.Errorf("netdisco device_auth: community do cadastro #%d: %w", e.ID, err)
		}
	}
	before, err := parseBlock(file)
	if err != nil {
		return nil, Changes{}, err
	}
	lines := splitLines(file)
	sec, err := findSection(lines)
	if err != nil {
		return nil, Changes{}, err
	}

	var out []string
	switch {
	case sec.key < 0 && len(entries) == 0:
		// Nada a pôr: o arquivo fica como está. (Um device_auth só com os
		// marcadores vale null, que o Netdisco trata como ausente.)
		return file, Changes{}, nil
	case sec.key < 0:
		// Sem device_auth: a lista nasce no fim do arquivo, só com o bloco.
		out = slices.Clone(lines)
		if n := len(out); n > 0 && strings.TrimSpace(out[n-1]) != "" {
			out = append(out, "")
		}
		out = append(out, "device_auth:")
		out = append(out, block("  ", entries)...)
	case sec.begin >= 0:
		out = slices.Concat(lines[:sec.begin], block(sec.indent, entries), lines[sec.end+1:])
	default:
		// Primeira vez: o bloco entra no início da lista, antes das
		// entradas manuais (as do Palantir só valem para o IP de cada uma).
		out = slices.Concat(lines[:sec.key+1], block(sec.indent, entries), lines[sec.key+1:])
	}
	got := []byte(strings.Join(out, "\n") + "\n")

	after, err := parseBlock(got)
	if err != nil {
		return nil, Changes{}, fmt.Errorf("conferir o arquivo montado: %w", err)
	}
	if len(after) != len(entries) {
		return nil, Changes{}, blockErr("o bloco montado tem %d entradas, esperadas %d", len(after), len(entries))
	}
	for _, e := range entries {
		if w, ok := after[e.ID]; !ok || w.ip != e.IP || w.community != e.Community.Reveal() {
			return nil, Changes{}, blockErr("a entrada %s não confere no arquivo montado", Tag(e.ID))
		}
	}
	return got, diff(before, after), nil
}

// Deployed lê do arquivo as entradas do bloco do Palantir: id do cadastro
// e IP (sem community).
func Deployed(file []byte) (map[int64]netip.Addr, error) {
	got, err := parseBlock(file)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]netip.Addr, len(got))
	for id, w := range got {
		out[id] = w.ip
	}
	return out, nil
}

func checkCommunity(c string) error {
	switch {
	case c == "":
		return errors.New("vazia")
	case len(c) > maxCommunity:
		return errors.New("longa demais")
	case strings.IndexFunc(c, func(r rune) bool { return unicode.IsControl(r) }) >= 0:
		return errors.New("com caractere de controle")
	}
	return nil
}

func splitLines(b []byte) []string {
	s := strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// section é onde fica o device_auth no arquivo (índices de linha; -1 se
// não existe).
type section struct {
	key, begin, end int
	indent          string
}

func isMarker(l, marker string) bool {
	return strings.HasPrefix(strings.TrimSpace(l), marker)
}

func findSection(lines []string) (section, error) {
	s := section{key: -1, begin: -1, end: -1, indent: "  "}
	for i, l := range lines {
		switch {
		case keyLine.MatchString(l):
			if s.key >= 0 {
				return s, blockErr("device_auth repetido")
			}
			s.key = i
		case keyInline.MatchString(l):
			return s, blockErr("device_auth na mesma linha da chave; use a lista em bloco (\"- tag: ...\")")
		}
	}
	for i, l := range lines {
		if (isMarker(l, beginMarker) || isMarker(l, endMarker)) && (s.key < 0 || i < s.key) {
			return s, blockErr("marcador do Palantir fora do device_auth (linha %d)", i+1)
		}
	}
	if s.key < 0 {
		return s, nil
	}
	end := len(lines)
	first := true
	for i := s.key + 1; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := l[:len(l)-len(strings.TrimLeft(l, " "))]
		if first {
			first = false
			if strings.HasPrefix(t, "-") {
				s.indent = ind
			}
		}
		// Fim da seção: outra chave no nível de cima.
		if ind == "" && !strings.HasPrefix(t, "-") {
			end = i
			break
		}
	}
	for i := s.key + 1; i < len(lines); i++ {
		l := lines[i]
		switch {
		case isMarker(l, beginMarker):
			if s.begin >= 0 || i >= end {
				return s, blockErr("marcador %q repetido ou fora do device_auth (linha %d)", beginMarker, i+1)
			}
			s.begin = i
			s.indent = l[:len(l)-len(strings.TrimLeft(l, " "))]
		case isMarker(l, endMarker):
			if s.begin < 0 || s.end >= 0 || i >= end {
				return s, blockErr("marcador %q sem o de início, repetido ou fora do device_auth (linha %d)", endMarker, i+1)
			}
			s.end = i
		}
	}
	if s.begin >= 0 && s.end < 0 {
		return s, blockErr("marcador %q sem o de fim", beginMarker)
	}
	return s, nil
}

// quote é o escalar YAML entre aspas simples (aspa simples vira duas).
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func block(indent string, entries []Entry) []string {
	out := []string{indent + beginLine}
	for _, e := range entries {
		out = append(out,
			indent+"- tag: "+quote(Tag(e.ID)),
			indent+"  only: "+quote(e.IP.Unmap().String()),
			indent+"  community: "+quote(e.Community.Reveal()))
	}
	return append(out, indent+endMarker)
}

// wired é uma entrada do bloco lida do arquivo.
type wired struct {
	ip        netip.Addr
	community string
}

// parseBlock confere o arquivo e lê as entradas do Palantir (tag
// palantir-<id>) do device_auth.
func parseBlock(file []byte) (map[int64]wired, error) {
	var doc struct {
		DeviceAuth yaml.Node `yaml:"device_auth"`
	}
	if err := yaml.Unmarshal(file, &doc); err != nil {
		// A mensagem do yaml pode citar o trecho do arquivo, com community:
		// só a linha vai para o erro (R10).
		return nil, blockErr("yaml inválido%s", yamlLine(err))
	}
	if _, err := findSection(splitLines(file)); err != nil {
		return nil, err
	}
	out := map[int64]wired{}
	n := doc.DeviceAuth
	switch n.Kind {
	case 0:
		return out, nil
	case yaml.ScalarNode:
		if n.Tag == "!!null" {
			return out, nil
		}
	case yaml.SequenceNode:
	default:
		return nil, blockErr("device_auth não é uma lista")
	}
	if n.Kind != yaml.SequenceNode {
		return nil, blockErr("device_auth não é uma lista")
	}
	for _, item := range n.Content {
		var e struct {
			Tag       string `yaml:"tag"`
			Only      any    `yaml:"only"`
			Community string `yaml:"community"`
		}
		if err := item.Decode(&e); err != nil {
			return nil, blockErr("entrada do device_auth na linha %d não é um mapa", item.Line)
		}
		m := tagRe.FindStringSubmatch(e.Tag)
		if m == nil {
			continue
		}
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return nil, blockErr("tag %q inválido", e.Tag)
		}
		if _, dup := out[id]; dup {
			return nil, blockErr("tag %q repetido", e.Tag)
		}
		only, _ := e.Only.(string)
		ip, err := netip.ParseAddr(only)
		if err != nil {
			return nil, blockErr("entrada %q sem um IP em only", e.Tag)
		}
		out[id] = wired{ip: ip.Unmap(), community: e.Community}
	}
	return out, nil
}

var lineRe = regexp.MustCompile(`line ([0-9]+)`)

func yamlLine(err error) string {
	if m := lineRe.FindStringSubmatch(err.Error()); m != nil {
		return " (linha " + m[1] + ")"
	}
	return ""
}

func diff(before, after map[int64]wired) Changes {
	var ch Changes
	label := func(id int64, w wired) string { return Tag(id) + " (" + w.ip.String() + ")" }
	ids := func(m map[int64]wired) []int64 {
		out := make([]int64, 0, len(m))
		for id := range m {
			out = append(out, id)
		}
		slices.Sort(out)
		return out
	}
	for _, id := range ids(after) {
		w := after[id]
		old, ok := before[id]
		switch {
		case !ok:
			ch.Added = append(ch.Added, label(id, w))
			ch.Touched = append(ch.Touched, id)
		case old != w:
			ch.Changed = append(ch.Changed, label(id, w))
			ch.Touched = append(ch.Touched, id)
		}
	}
	for _, id := range ids(before) {
		if _, ok := after[id]; !ok {
			ch.Removed = append(ch.Removed, label(id, before[id]))
		}
	}
	return ch
}

// HasBlock diz se o arquivo já tem os marcadores do Palantir.
func HasBlock(file []byte) bool {
	return bytes.Contains(file, []byte(beginMarker))
}
