package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/joaoartur-mk0/inet-palantir/internal/export"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// exportQuerier é o que o export lê do banco do Palantir (M6.3).
type exportQuerier interface {
	LatestTopologySnapshot(ctx context.Context) (store.LatestTopologySnapshotRow, error)
	GetVLANPath(ctx context.Context, vlanID int32) (store.GetVLANPathRow, error)
}

var errNothingToExport = errors.New("nada para exportar")

// exportGraph monta o grafo da topologia de um site (ou de todos, com *)
// ou o caminho de uma VLAN, como gravados pelo último ciclo completo.
func exportGraph(ctx context.Context, q exportQuerier, site string, vlan int) (export.Graph, error) {
	if vlan > 0 {
		row, err := q.GetVLANPath(ctx, int32(vlan)) // #nosec G115 -- 1..4094 conferido em runExport
		if errors.Is(err, pgx.ErrNoRows) {
			return export.Graph{}, fmt.Errorf("%w: VLAN %d sem caminho gravado no último ciclo completo", errNothingToExport, vlan)
		}
		if err != nil {
			return export.Graph{}, fmt.Errorf("ler o caminho da VLAN %d: %w", vlan, err)
		}
		p, err := vlanpath.DecodeStored(row.Hops, row.Detail)
		if err != nil {
			return export.Graph{}, fmt.Errorf("VLAN %d: %w", vlan, err)
		}
		return export.FromPath(p), nil
	}
	row, err := q.LatestTopologySnapshot(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return export.Graph{}, fmt.Errorf("%w: ainda não há foto da topologia (rode um reconcile completo)", errNothingToExport)
	}
	if err != nil {
		return export.Graph{}, fmt.Errorf("ler a foto da topologia: %w", err)
	}
	m, err := topology.MapFromSnapshot(row.Payload, site)
	if err != nil {
		return export.Graph{}, err
	}
	if site != "" && site != topology.AllSites && !slices.Contains(m.Sites, site) {
		return export.Graph{}, fmt.Errorf("%w: POP %q fora da foto da topologia", errNothingToExport, site)
	}
	return export.FromMap(m), nil
}

// runExport grava a topologia ou o caminho de uma VLAN em DOT ou draw.io.
// Só lê o banco do Palantir.
func runExport(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("export", stdout)
	var cf configFlags
	cf.register(fs)
	format := fs.String("format", export.FormatDOT, "formato: dot ou drawio")
	site := fs.String("site", "", "POP da topologia (vazio: o primeiro; *: todos)")
	vlan := fs.Int("vlan", 0, "exporta o caminho desta VLAN (1-4094) em vez da topologia")
	out := fs.String("out", "-", "arquivo de saída (-: saída padrão)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := checkExportFlags(fs, *format, *site, *vlan); err != nil {
		return err
	}
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("abrir o banco do Palantir: %w", err)
	}
	defer pool.Close()
	return writeExport(ctx, store.New(pool), *format, *site, *vlan, *out, stdout)
}

func checkExportFlags(fs *flag.FlagSet, format, site string, vlan int) error {
	if format != export.FormatDOT && format != export.FormatDrawIO {
		return usageError{fmt.Errorf("--format %q inválido: use dot ou drawio", format)}
	}
	vlanSet := false
	fs.Visit(func(f *flag.Flag) { vlanSet = vlanSet || f.Name == "vlan" })
	if vlanSet && (vlan < 1 || vlan > 4094) {
		return usageError{fmt.Errorf("--vlan %d inválida: use 1 a 4094", vlan)}
	}
	if vlanSet && site != "" {
		return usageError{errors.New("use --site ou --vlan, não os dois")}
	}
	return nil
}

func writeExport(ctx context.Context, q exportQuerier, format, site string, vlan int, out string, stdout io.Writer) error {
	g, err := exportGraph(ctx, q, site, vlan)
	if err != nil {
		return err
	}
	body, err := export.Render(g, format)
	if err != nil {
		return err
	}
	if out == "-" {
		if _, err := stdout.Write(body); err != nil {
			return fmt.Errorf("escrever a exportação: %w", err)
		}
		return nil
	}
	if err := os.WriteFile(out, body, 0o600); err != nil {
		return fmt.Errorf("gravar %s: %w", out, err)
	}
	fmt.Fprintf(stdout, "%s gravado (%d nós, %d ligações).\n", out, len(g.Nodes), len(g.Edges))
	return nil
}
