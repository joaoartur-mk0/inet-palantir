package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// runVLANPath lê o Netdisco e o LibreNMS, monta a visão mesclada e imprime
// os caminhos de VLAN (M6.1). Só leitura: nada é gravado em nenhuma
// ferramenta nem no banco.
func runVLANPath(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("vlanpath", stdout)
	var cf configFlags
	cf.register(fs)
	format := fs.String("format", "text", "text ou json")
	timeout := fs.Duration("timeout", 10*time.Minute, "prazo total da leitura das fontes")
	var vlans listFlag
	fs.Var(&vlans, "vlan", "VID a mostrar (repetível; padrão: todas)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *format != "text" && *format != "json" {
		return usageError{fmt.Errorf("--format %q inválido: use text ou json", *format)}
	}
	if *timeout <= 0 {
		return usageError{fmt.Errorf("--timeout %s inválido: deve ser maior que zero", *timeout)}
	}
	want := map[uint16]bool{}
	for _, v := range vlans {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 4094 {
			return usageError{fmt.Errorf("--vlan %q inválida: use um VID de 1 a 4094", v)}
		}
		want[uint16(n)] = true // #nosec G115 -- 1..4094 conferido acima
	}
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	log := newLogger(os.Stderr, cfg.Env).With("component", "vlanpath")
	clients, err := newSourceClients(cfg, log, roleCLI)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	observers := map[string]sources.Observer{
		sourceNetdisco: clients.netdiscoObserver(cfg, log),
		sourceLibreNMS: clients.librenmsObserver(cfg, log),
	}
	o := observeSources(ctx, []string{sourceLibreNMS, sourceNetdisco}, observers, sources.Scope{})
	if len(o.obs) == 0 {
		return o.err()
	}
	paths := vlanpath.Compute(normalize.Merge(o.obs...), cfg.VLANPath.Declared())
	if len(want) > 0 {
		kept := paths[:0]
		for _, p := range paths {
			if want[p.VLAN] {
				kept = append(kept, p)
			}
		}
		paths = kept
	}
	if *format == "json" {
		err = writeJSON(stdout, paths)
	} else {
		err = printVLANPaths(stdout, paths, o.failed)
	}
	if err != nil {
		return err
	}
	// Com uma fonte fora, os caminhos podem estar incompletos: imprime o
	// que foi possível e sai com erro.
	return o.err()
}

// printVLANPaths imprime um bloco por VLAN: status, origens, passos e o
// que falta.
func printVLANPaths(w io.Writer, paths []vlanpath.Path, failed []error) error {
	for _, err := range failed {
		fmt.Fprintf(w, "Fonte indisponível: %v\n", err)
	}
	if len(paths) == 0 {
		fmt.Fprintln(w, "Nenhuma VLAN.")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, p := range paths {
		title := fmt.Sprintf("VLAN %d", p.VLAN)
		if p.Name != "" {
			title += " (" + p.Name + ")"
		}
		fmt.Fprintf(tw, "\n%s: %s\n", title, p.Status)
		for _, o := range p.Origins {
			fmt.Fprintf(tw, "  origem\t%s\t%s|%s\n", o.Kind, o.Device, o.Interface)
		}
		for _, h := range p.Hops {
			tag := "tagged"
			if !h.Tagged {
				tag = "sem tag"
			}
			extra := ""
			if h.Unverified {
				extra = "\t(não informa VLANs)"
			}
			fmt.Fprintf(tw, "  %s|%s\t-> %s|%s\t%s%s\n", h.From, h.OutIf, h.Device, h.InIf, tag, extra)
		}
		if len(p.Unreached) > 0 {
			fmt.Fprintf(tw, "  não alcançados\t%s\n", strings.Join(p.Unreached, ", "))
		}
		for _, r := range p.Reasons {
			fmt.Fprintf(tw, "  parcial\t%s\n", r)
		}
		if p.Loop {
			fmt.Fprintf(tw, "  laço\tos devices desta VLAN formam um laço\n")
		}
	}
	return tw.Flush()
}
