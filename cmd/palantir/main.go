// Command palantir é o binário único do INET Palantir: API, portal, workers e
// as operações sob demanda (importação, reconciliação, coleta, provisionamento).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
)

// Preenchidos pelo Makefile via -ldflags.
var (
	version = "dev"
	commit  = "desconhecido"
)

// errNotImplemented indica um subcomando previsto no roadmap e ainda não entregue.
var errNotImplemented = errors.New("não implementado")

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string, stdout io.Writer) error
}

func commands() []command {
	return []command{
		{name: "serve", summary: "API, portal e workers", run: runServe},
		{name: "migrate", summary: "migrações do Palantir e do River", run: runMigrate},
		{name: "collect", summary: "coleta e imprime a observação normalizada", run: runCollect},
		{name: "vlanpath", summary: "calcula e imprime os caminhos de VLAN a partir das fontes (só leitura)", run: runVLANPath},
		{name: "import", summary: "cadastra no NetBox o que as fontes observam (dry-run por padrão)", run: runImport},
		{name: "provision", summary: "provisiona um device no LibreNMS e no Netdisco", run: notImplemented("0.4")},
		{name: "reconcile", summary: "um ciclo completo de reconciliação sob demanda", run: runReconcile},
		{name: "netbox-init", summary: "cria no NetBox o cadastro base da importação: custom fields, tags, platforms e roles (dry-run por padrão)", run: runNetboxInit},
		{name: "export", summary: "grava a topologia ou o caminho de uma VLAN em DOT ou draw.io (só leitura do banco)", run: runExport},
		{name: "summary", summary: "mostra (e com --send envia) o resumo das últimas 24 horas", run: runSummary},
		{name: "check", summary: "testa o acesso ao NetBox, ao Netdisco e ao LibreNMS com a configuração atual", run: runCheck},
		{name: "secret", summary: "lista e troca os segredos do secrets.yaml sem exibir os valores", run: runSecret},
		{name: "setup", summary: "instalador: gera config.yaml e secrets.yaml (produção ou testes)", run: runSetup},
		{name: "fakeserver", summary: "simula Netdisco e LibreNMS (só ambiente local)", run: runFakeserver},
	}
}

func notImplemented(since string) func(context.Context, []string, io.Writer) error {
	return func(context.Context, []string, io.Writer) error {
		return fmt.Errorf("%w: previsto para a versão %s", errNotImplemented, since)
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// No primeiro sinal começa o desligamento gracioso e o tratamento padrão
	// volta: um segundo Ctrl+C ou SIGTERM encerra o processo na hora.
	go func() {
		<-ctx.Done()
		stop()
	}()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run executa o subcomando pedido e devolve o código de saída do processo.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}

	switch args[0] {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "palantir %s (commit %s)\n", version, commit)
		return 0
	}

	for _, c := range commands() {
		if c.name != args[0] {
			continue
		}
		if err := c.run(ctx, args[1:], stdout); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			fmt.Fprintf(stderr, "palantir %s: %v\n", c.name, err)
			if errors.As(err, new(usageError)) {
				return 2
			}
			return 1
		}
		return 0
	}

	fmt.Fprintf(stderr, "palantir: comando desconhecido %q\n\n", args[0])
	usage(stderr)
	return 2
}

func usage(w io.Writer) {
	fmt.Fprintf(w, "INET Palantir %s\n\nUso:\n  palantir <comando> [opções]\n\nComandos:\n", version)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range commands() {
		fmt.Fprintf(tw, "  %s\t%s\n", c.name, c.summary)
	}
	_ = tw.Flush()
	fmt.Fprint(w, "\nOpções globais:\n  -h, --help     mostra esta ajuda\n  -v, --version  mostra a versão\n")
}
