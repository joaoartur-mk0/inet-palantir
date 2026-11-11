package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
)

// Fontes aceitas por palantir collect.
const (
	sourceAll      = "all"
	sourceNetdisco = "netdisco"
	sourceLibreNMS = "librenms"
	sourceNetBox   = "netbox"
)

// listFlag aceita a flag repetida ou com valores separados por vírgula.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*l = append(*l, p)
		}
	}
	return nil
}

// errSourceFailed: alguma fonte não respondeu; o que foi lido é impresso
// mesmo assim e o processo sai com erro.
var errSourceFailed = errors.New("fonte indisponível")

// runCollect lê as fontes e imprime a observação normalizada. Só leitura:
// nada é gravado em nenhuma ferramenta.
func runCollect(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("collect", stdout)
	var cf configFlags
	cf.register(fs)
	source := fs.String("source", sourceAll, "all (Netdisco e LibreNMS mesclados), netdisco, librenms ou netbox")
	format := fs.String("format", "text", "text ou json")
	timeout := fs.Duration("timeout", 10*time.Minute, "prazo total da coleta")
	var devices listFlag
	fs.Var(&devices, "device", "device por nome ou IP de gerência (repetível; padrão: todos)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if !slices.Contains([]string{sourceAll, sourceNetdisco, sourceLibreNMS, sourceNetBox}, *source) {
		return usageError{fmt.Errorf("--source %q inválida: use all, netdisco, librenms ou netbox", *source)}
	}
	if *timeout <= 0 {
		return usageError{fmt.Errorf("--timeout %s inválido: deve ser maior que zero", *timeout)}
	}
	if *format != "text" && *format != "json" {
		return usageError{fmt.Errorf("--format %q inválido: use text ou json", *format)}
	}
	cfg, err := cf.load()
	if err != nil {
		return err
	}
	// Logs vão para stderr para não misturar com a saída.
	log := newLogger(os.Stderr, cfg.Env).With("component", "collect")
	clients, err := newSourceClients(cfg, log)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	scope := sources.Scope{Devices: devices}

	if *source == sourceNetBox {
		in, err := clients.netbox.SnapshotScope(ctx, scope)
		if err != nil {
			return fmt.Errorf("ler o netbox: %w", err)
		}
		if *format == "json" {
			return writeJSON(stdout, in)
		}
		return printIntended(stdout, in)
	}

	observers := map[string]sources.Observer{
		sourceNetdisco: clients.netdiscoObserver(cfg, log),
		sourceLibreNMS: clients.librenmsObserver(cfg, log),
	}
	names := []string{*source}
	if *source == sourceAll {
		names = []string{sourceLibreNMS, sourceNetdisco}
	}
	// As fontes são independentes e cada uma tem seus limites (R12): leem
	// ao mesmo tempo, e o prazo total vale para a mais lenta.
	results := make([]*model.Observation, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Go(func() {
			results[i], errs[i] = observers[n].Observe(ctx, scope)
		})
	}
	wg.Wait()
	var obs []*model.Observation
	var failed []error
	for i, n := range names {
		if errs[i] != nil {
			failed = append(failed, fmt.Errorf("%s: %w", n, errs[i]))
			continue
		}
		obs = append(obs, results[i])
	}

	if *source != sourceAll {
		if len(obs) == 0 {
			return errors.Join(failed...)
		}
		if *format == "json" {
			return writeJSON(stdout, obs[0])
		}
		return printView(stdout, normalize.Merge(obs[0]), nil)
	}
	view := normalize.Merge(obs...)
	for i, n := range names {
		if errs[i] != nil {
			view.Unavailable = append(view.Unavailable, model.SourceError{Source: model.Origin(n), Error: errs[i].Error()})
		}
	}
	if *format == "json" {
		err = writeJSON(stdout, view)
	} else {
		err = printView(stdout, view, failed)
	}
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("%w: %w", errSourceFailed, errors.Join(failed...))
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(v)
}

func optBool(b *bool) string {
	switch {
	case b == nil:
		return "?"
	case *b:
		return "up"
	default:
		return "down"
	}
}

func vlanList(native *uint16, tagged []uint16) string {
	var parts []string
	if native != nil {
		parts = append(parts, fmt.Sprintf("nativa %d", *native))
	}
	if len(tagged) > 0 {
		vs := make([]string, len(tagged))
		for i, v := range tagged {
			vs[i] = fmt.Sprint(v)
		}
		parts = append(parts, "tagged "+compactList(vs))
	}
	return strings.Join(parts, ", ")
}

// compactList encurta listas longas de VLAN para a saída de texto.
func compactList(vs []string) string {
	if len(vs) > 12 {
		return strings.Join(vs[:12], ",") + fmt.Sprintf(",… (%d)", len(vs))
	}
	return strings.Join(vs, ",")
}

// printView imprime a visão mesclada: um bloco por device, com a origem de
// cada dado, depois divergências e falhas. Sem horários, para que duas
// coletas iguais deem a mesma saída.
func printView(w io.Writer, v *model.View, failed []error) error {
	var srcs []string
	for _, s := range v.Sources {
		srcs = append(srcs, fmt.Sprintf("%s (%d devices)", s.Source, s.Devices))
	}
	fmt.Fprintf(w, "Fontes: %s\n", cmp.Or(strings.Join(srcs, ", "), "nenhuma"))
	fmt.Fprintln(w, "Portas listadas: tagged, agregadas ou com vizinho (todas com --format json).")
	for _, err := range failed {
		fmt.Fprintf(w, "Fonte indisponível: %v\n", err)
	}

	ifs := map[string][]model.Interface{}
	for _, i := range v.Interfaces {
		ifs[i.Device] = append(ifs[i.Device], i)
	}
	links := map[string][]model.Link{}
	for _, l := range v.Links {
		links[l.A.Device] = append(links[l.A.Device], l)
		if l.B.Device != l.A.Device {
			links[l.B.Device] = append(links[l.B.Device], l)
		}
	}
	vlans := map[string]int{}
	for _, vl := range v.VLANs {
		vlans[vl.Device]++
	}
	ips := map[string]int{}
	for _, ip := range v.IPs {
		ips[ip.Device]++
	}

	for _, d := range v.Devices {
		fmt.Fprintf(w, "\n%s  %s  %s\n", d.Name, cmp.Or(d.Platform, "platform desconhecida"), ipOrDash(d))
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, f := range []struct{ label, field, value string }{
			{"modelo", "model", d.Model}, {"serial", "serial", d.Serial}, {"versão", "version", d.Version},
		} {
			if f.value != "" {
				fmt.Fprintf(tw, "  %s\t%s\t(%s)\n", f.label, f.value, d.FieldOrigins[f.field])
			}
		}
		up := 0
		for _, i := range ifs[d.Name] {
			if i.OperUp != nil && *i.OperUp {
				up++
			}
		}
		fmt.Fprintf(tw, "  resumo\t%d interfaces (%d up), %d VLANs, %d IPs, %d enlaces\t\n", len(ifs[d.Name]), up, vlans[d.Name], ips[d.Name], len(links[d.Name]))
		withLink := map[string]bool{} // portas deste device com vizinho
		for _, l := range links[d.Name] {
			if l.A.Device == d.Name {
				withLink[l.A.Interface] = true
			}
			if l.B.Device == d.Name {
				withLink[l.B.Interface] = true
			}
		}
		for _, i := range ifs[d.Name] {
			// No texto, só as portas que importam para o caminho de VLAN:
			// tagged, agregadas ou com vizinho. Todas estão no --format json.
			if len(i.TaggedVLANs) == 0 && i.Parent == "" && !withLink[i.Name] {
				continue
			}
			vl := vlanList(i.NativeVLAN, i.TaggedVLANs)
			extra := []string{optBool(i.OperUp)}
			if vl != "" {
				extra = append(extra, vl)
			}
			if i.Parent != "" {
				extra = append(extra, "em "+i.Parent)
			}
			fmt.Fprintf(tw, "  %s\t%s\t(%s)\n", i.Name, strings.Join(extra, "; "), origins(i.FieldOrigins))
		}
		for _, l := range links[d.Name] {
			local, remote := l.A, l.B
			if local.Device != d.Name {
				local, remote = remote, local
			}
			src := cmp.Or(string(l.Source), "protocolo não informado")
			fmt.Fprintf(tw, "  vizinho\t%s -> %s %s\t(%s; %s)\n", local.Interface, remote.Device, remote.Interface, src, joinOrigins(l.Origins))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}

	fmt.Fprintf(w, "\nDivergências: %d\n", len(v.Divergences))
	for _, d := range v.Divergences {
		var others []string
		for _, c := range d.Candidates {
			others = append(others, fmt.Sprintf("%s=%s", c.Origin, c.Value))
		}
		fmt.Fprintf(w, "  %s %s %s: fica %s de %s (%s); %s\n", d.Kind, d.Key, d.Field, d.Chosen.Value, d.Chosen.Origin, d.Reason, strings.Join(others, " "))
	}
	fmt.Fprintf(w, "\nFalhas: %d\n", len(v.Failures))
	for _, f := range v.Failures {
		fmt.Fprintf(w, "  %s: %s\n", f.Device, f.Error)
	}
	return nil
}

func ipOrDash(d model.Device) string {
	if d.MgmtIP.IsValid() {
		return d.MgmtIP.String()
	}
	return "-"
}

// origins resume as fontes que contribuíram com os campos de uma interface.
func origins(fo map[string]model.Origin) string {
	var os []model.Origin
	for _, o := range fo {
		if !slices.Contains(os, o) {
			os = append(os, o)
		}
	}
	return joinOrigins(os)
}

func joinOrigins(os []model.Origin) string {
	s := make([]string, len(os))
	for i, o := range os {
		s[i] = string(o)
	}
	slices.Sort(s)
	return strings.Join(s, ", ")
}

// printIntended imprime o estado pretendido lido do NetBox.
func printIntended(w io.Writer, in *model.Intended) error {
	fmt.Fprintf(w, "NetBox: %d devices, %d interfaces, %d cabos, %d IPs, %d VLANs\n",
		len(in.Devices), len(in.Interfaces), len(in.Links), len(in.IPs), len(in.VLANs))
	ifs := map[string]int{}
	for _, i := range in.Interfaces {
		ifs[i.Device]++
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\nDEVICE\tPLATFORM\tIP\tSTATUS\tTAGS\tINTERFACES\tCOLETA")
	for _, d := range in.Devices {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", d.Name, cmp.Or(d.Platform, "-"), ipOrDash(d),
			cmp.Or(d.Status, "-"), cmp.Or(strings.Join(d.Tags, ","), "-"), ifs[d.Name], cmp.Or(d.Collect, "-"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(in.Links) > 0 {
		fmt.Fprintln(w, "\nCabos:")
		for _, l := range in.Links {
			fmt.Fprintf(w, "  %s %s <-> %s %s (%s)\n", l.A.Device, l.A.Interface, l.B.Device, l.B.Interface, cmp.Or(string(l.Source), "-"))
		}
	}
	return nil
}
