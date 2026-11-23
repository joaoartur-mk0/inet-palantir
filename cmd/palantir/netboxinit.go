package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/netboxinit"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
)

// adminTokenEnv é a variável do token de administrador do netbox-init.
const adminTokenEnv = "PALANTIR_NETBOX_ADMIN_TOKEN" //nolint:gosec // nome da variável, não credencial

// errInitFailed indica objetos do cadastro base que não foram criados.
var errInitFailed = errors.New("há objetos do cadastro base que não foram criados")

// errInitDivergent indica objetos existentes diferentes do esperado: o
// comando não os altera, mas a importação pode ser recusada por causa deles.
var errInitDivergent = errors.New("há objetos do cadastro base diferentes do esperado; ajuste-os no NetBox (o netbox-init não altera o que existe)")

// runNetboxInit deixa o NetBox pronto para a importação (M2.5): cria o
// cadastro base (choice sets, custom fields, tags, fabricantes, platforms e
// as roles de import.roles). Simula por padrão (R2). Com --apply, usa um
// token de administrador do NetBox pedido sem eco ou lido de
// PALANTIR_NETBOX_ADMIN_TOKEN, nunca gravado nem exibido (R10): o token de
// serviço do Palantir não precisa de permissão para criar custom fields.
// Sites e o usuário palantir são manuais.
func runNetboxInit(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("netbox-init", stdout)
	var cf configFlags
	cf.register(fs)
	apply := fs.Bool("apply", false, "cria no NetBox (sem ela, só mostra o que seria criado)")
	timeout := fs.Duration("timeout", 5*time.Minute, "prazo do comando inteiro")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return usageError{errors.New("--timeout deve ser maior que zero")}
	}
	cfg, err := cf.load()
	if err != nil {
		return err
	}
	mode := model.DryRun
	if *apply {
		mode = model.Apply
	}

	// Simulação lê com o token de serviço se não houver o de administrador;
	// a gravação exige o de administrador.
	token, err := adminToken(stdout, mode == model.Apply)
	if err != nil {
		return err
	}
	service := token.IsZero()
	if service {
		token = cfg.Secrets.NetBoxToken
	}
	log := newLogger(io.Discard, cfg.Env)
	store, err := netbox.NewStore(cfg.NetBox.URL, cfg.NetBox.API, token, log)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	st, err := store.BaseState(ctx)
	if err != nil {
		if service {
			return fmt.Errorf("ler o cadastro base do NetBox com o token de serviço (ele precisa de view em custom fields, choice sets, tags, fabricantes, platforms, roles e sites; ou use o token de administrador em %s): %w", adminTokenEnv, err)
		}
		return fmt.Errorf("ler o cadastro base do NetBox: %w", err)
	}
	plan := netboxinit.Build(st, cfg.Import)
	res := netboxinit.Apply(ctx, store, mode, st, plan)
	printNetboxInit(stdout, mode, plan, res)
	if len(res.Failed) > 0 {
		return errInitFailed
	}
	if len(plan.Divergent) > 0 {
		return errInitDivergent
	}
	return nil
}

// adminToken lê o token de administrador de PALANTIR_NETBOX_ADMIN_TOKEN ou,
// só com --apply, pede sem eco no terminal. A simulação nunca pergunta: sem
// a variável, lê com o token de serviço.
func adminToken(stdout io.Writer, required bool) (config.Secret, error) {
	if v := normalizeSecret("netbox_admin_token", os.Getenv(adminTokenEnv)); v != "" {
		return config.NewSecret(v), nil
	}
	if !required {
		return config.Secret{}, nil
	}
	if !setupIO.isTTY() {
		return config.Secret{}, fmt.Errorf("--apply precisa do token de administrador do NetBox: defina %s ou rode num terminal", adminTokenEnv)
	}
	v, err := setupIO.noEchoFn("Token v2 de administrador do NetBox, usado só agora e não gravado (não aparece na tela): ", stdout)
	if err != nil {
		return config.Secret{}, err
	}
	if v = normalizeSecret("netbox_admin_token", v); v == "" {
		return config.Secret{}, errors.New("token de administrador vazio")
	}
	return config.NewSecret(v), nil
}

func printNetboxInit(w io.Writer, mode model.Mode, p netboxinit.Plan, res netboxinit.Result) {
	fmt.Fprintf(w, "Cadastro base do NetBox (%s)\n\n", mode)
	switch {
	case len(p.Create) == 0 && len(p.Divergent) == 0:
		fmt.Fprintln(w, "Nada a criar: o cadastro base já está completo.")
	case len(p.Create) == 0:
		fmt.Fprintln(w, "Nada a criar.")
	case mode == model.Apply:
		if len(res.Created) > 0 {
			fmt.Fprintln(w, "Criados:")
			for _, c := range res.Created {
				fmt.Fprintf(w, "  - %s\n", c)
			}
		}
	default:
		fmt.Fprintln(w, "A criar:")
		for _, a := range p.Create {
			fmt.Fprintf(w, "  - %s %s\n", a.Kind, a.Key)
		}
	}
	fmt.Fprintf(w, "Já existentes: %d\n", p.Existing)
	if len(p.Divergent) > 0 {
		fmt.Fprintln(w, "Diferentes do esperado (não alterados; ajuste no NetBox se a importação precisar):")
		for _, d := range p.Divergent {
			fmt.Fprintf(w, "  - %s\n", d)
		}
	}
	if len(res.Failed) > 0 {
		fmt.Fprintln(w, "Não criados:")
		for _, f := range res.Failed {
			fmt.Fprintf(w, "  - %s\n", f)
		}
	}
	if len(p.MissingSites) > 0 {
		fmt.Fprintln(w, "Sites de import.sites que não existem no NetBox (crie à mão, pelo slug):")
		for _, s := range p.MissingSites {
			fmt.Fprintf(w, "  - %s\n", s)
		}
	}
	if mode == model.DryRun {
		fmt.Fprintln(w, "\nDry-run: nada foi gravado. Use --apply para criar.")
	}
}
