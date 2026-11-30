package importer

import (
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Sheets são as planilhas, na ordem em que são gravadas.
var Sheets = []string{SheetDevices, SheetInterfaces, SheetVLANs, SheetIPs, SheetLinks, SheetUnresolved}

var header = []string{"objeto", "campo", "netbox", "netdisco", "librenms", "escolhido", "regra", "acao"}

// WriteCSV grava uma planilha por tipo de objeto em dir (M2.2), sempre com
// cabeçalho, mesmo vazia. Os mesmos dados dão os mesmos arquivos. Devolve
// os caminhos gravados.
func WriteCSV(dir string, res *Result) ([]string, error) {
	// Diretório precisa do bit x: 0750 é o layout de deploy-lxc.md.
	// nosemgrep: incorrect-default-permission
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("criar %s: %w", dir, err)
	}
	bySheet := map[string][][]string{}
	for _, r := range res.Rows {
		bySheet[r.Sheet] = append(bySheet[r.Sheet], []string{r.Object, r.Field, r.NetBox, r.Netdisco, r.LibreNMS, r.Chosen, r.Reason, r.Action})
	}
	var files []string
	for _, s := range Sheets {
		path := filepath.Join(dir, s+".csv")
		if err := writeSheet(path, bySheet[s]); err != nil {
			return files, err
		}
		files = append(files, path)
	}
	return files, nil
}

func writeSheet(path string, rows [][]string) (err error) {
	// 0640 dentro do diretório 0750 do usuário palantir (deploy-lxc.md).
	// nosemgrep: incorrect-default-permission
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640) // #nosec G304 G302 -- caminho vem da configuração ou da flag --out; 0640 dentro do diretório 0750 do usuário palantir (deploy-lxc.md), sem segredos
	if err != nil {
		return fmt.Errorf("criar %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	w := csv.NewWriter(f)
	if err := w.Write(header); err != nil {
		return fmt.Errorf("gravar %s: %w", path, err)
	}
	for _, r := range rows {
		for i := range r {
			r[i] = cell(r[i])
		}
		if err := w.Write(r); err != nil {
			return fmt.Errorf("gravar %s: %w", path, err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return fmt.Errorf("gravar %s: %w", path, err)
	}
	return nil
}

// Clean tira de um valor o que o PostgreSQL recusa num campo text (o byte
// NUL, comum em strings SNMP preenchidas) e troca UTF-8 inválido. Vale
// para o CSV e para import_rows (ADR 0007), que assim continuam iguais.
func Clean(v string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(v, "\x00", ""), "\uFFFD")
}

// cell limpa o valor (Clean) e neutraliza o que uma planilha executaria
// como fórmula (descrições de porta vêm dos equipamentos).
func cell(v string) string {
	v = Clean(v)
	if v != "" && strings.ContainsAny(v[:1], "=+-@\t\r") {
		return "'" + v
	}
	return v
}
