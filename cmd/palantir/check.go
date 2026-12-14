package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

// errCheckFailed indica que alguma ferramenta não respondeu como devia.
var errCheckFailed = errors.New("há ferramentas com problema")

// runCheck testa o acesso a cada ferramenta com a configuração atual: uma
// leitura autenticada leve em cada uma (as mesmas do /readyz). Serve para
// confirmar um token trocado sem rodar uma importação. Só lê (R2).
func runCheck(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("check", stdout)
	var cf configFlags
	cf.register(fs)
	timeout := fs.Duration("timeout", time.Minute, "prazo do teste inteiro; cada ferramenta tem também o timeout da configuração")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return usageError{errors.New("--timeout deve ser maior que zero")}
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	log := newLogger(io.Discard, cfg.Env)
	clients, err := newSourceClients(cfg, log, roleCLI)
	if err != nil {
		return err
	}
	checks := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"netbox", clients.netbox.Ping},
		{"netdisco", clients.netdisco.Ping},
		{"librenms", clients.librenms.Ping},
	}
	results := make([]error, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() { results[i] = c.fn(ctx) })
	}
	wg.Wait()

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	failed := false
	for i, c := range checks {
		fmt.Fprintf(tw, "%s\t%s\n", c.name, checkVerdict(results[i]))
		failed = failed || results[i] != nil
	}
	// Listas opcionais da M4.7: sem permissão, o ciclo segue sem elas; aqui
	// só avisa, sem falhar o check.
	if results[0] == nil {
		verdict := "ok"
		if miss := clients.netbox.OptionalAccess(ctx); len(miss) > 0 {
			verdict = "aviso: sem permissão de leitura em " + strings.Join(miss, ", ") +
				" (sem elas o Palantir não cria wireless links nem bundles; veja deploy-lxc.md)"
		}
		fmt.Fprintf(tw, "netbox (conexões)\t%s\n", verdict)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if failed {
		return errCheckFailed
	}
	return nil
}

// checkVerdict resume o resultado para o operador. A mensagem de erro das
// fontes nunca contém o token (R10).
func checkVerdict(err error) string {
	if err == nil {
		return "ok"
	}
	var se *httpapi.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "credencial recusada: " + err.Error()
		case http.StatusNotFound:
			return "rota não encontrada, confira a URL: " + err.Error()
		}
		return "erro: " + err.Error()
	}
	return "inacessível: " + err.Error()
}
