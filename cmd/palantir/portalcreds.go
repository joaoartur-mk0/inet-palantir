package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
)

// Opções das credenciais do formulário do device.
const (
	snmpV2c        = "v2c"
	routerOSAPISSL = "api-ssl"
	routerOSREST   = "rest"
	// maxCredLen é o tamanho máximo de usuário, opção e segredo.
	maxCredLen = 256
)

// deviceCreds são as credenciais por device (ADR 0010), cifradas no banco
// (R10). O portal só vê o resumo, sem segredo.
type deviceCreds interface {
	Save(ctx context.Context, id int64, p config.CredentialProfile, user string) error
	Remove(ctx context.Context, id int64, kind, user string) error
	Summary(ctx context.Context, id int64) ([]confstore.CredentialSummary, error)
}

var _ deviceCreds = confstore.DeviceCredentials{}

// credPlan é o que o formulário muda nas credenciais do device: os blocos
// a gravar (segredo vazio mantém o guardado) e os tipos que saem.
type credPlan struct {
	save   config.CredentialProfile
	remove []string
}

func (p credPlan) empty() bool {
	return p.save == (config.CredentialProfile{}) && len(p.remove) == 0
}

// kinds são os tipos que o plano grava.
func (p credPlan) kinds() []string {
	var out []string
	if p.save.SNMP != nil {
		out = append(out, confstore.CredSNMP)
	}
	if p.save.SSH != nil {
		out = append(out, confstore.CredSSH)
	}
	if p.save.Telnet != nil {
		out = append(out, confstore.CredTelnet)
	}
	if p.save.RouterOS != nil {
		out = append(out, confstore.CredRouterOS)
	}
	return out
}

// planCreds confere os blocos do formulário contra o que o device já tem
// guardado (stored): segredo em branco só vale para um tipo guardado; um
// tipo guardado sem bloco sai do device; com Monitorar, SNMP é obrigatório
// (R7). Nenhum segredo entra na mensagem de erro (R10).
func planCreds(in portal.Credentials, stored []confstore.CredentialSummary, monitored bool) (credPlan, error) {
	var p credPlan
	has := func(kind string) bool {
		return slices.ContainsFunc(stored, func(s confstore.CredentialSummary) bool { return s.Kind == kind })
	}
	check := func(what string, b *portal.BlockInput, kind string, needUser bool) (user string, err error) {
		user = strings.TrimSpace(b.User)
		switch {
		case len(b.User) > maxCredLen || len(b.Option) > maxCredLen || len(b.Secret) > maxCredLen:
			return "", decisionErr(http.StatusBadRequest, "%s: valor longo demais", what)
		case needUser && user == "":
			return "", decisionErr(http.StatusBadRequest, "%s: informe o usuário", what)
		case b.Secret == "" && !has(kind):
			return "", decisionErr(http.StatusBadRequest, "%s: informe a %s", what, secretLabel(kind))
		}
		return user, nil
	}
	if b := in.SNMP; b != nil {
		if _, err := check("SNMP", b, confstore.CredSNMP, false); err != nil {
			return p, err
		}
		version := strings.TrimSpace(b.Option)
		if version == "" {
			version = snmpV2c
		}
		if version != snmpV2c {
			return p, decisionErr(http.StatusBadRequest, "SNMP: versão %q não suportada (use v2c)", version)
		}
		p.save.SNMP = &config.SNMPCredential{Version: version, Community: secretOrZero(b.Secret)}
	}
	if b := in.SSH; b != nil {
		user, err := check("SSH", b, confstore.CredSSH, true)
		if err != nil {
			return p, err
		}
		p.save.SSH = &config.SSHCredential{User: user, Password: secretOrZero(b.Secret)}
	}
	if b := in.Telnet; b != nil {
		user, err := check("Telnet", b, confstore.CredTelnet, true)
		if err != nil {
			return p, err
		}
		p.save.Telnet = &config.TelnetCredential{User: user, Password: secretOrZero(b.Secret)}
	}
	if b := in.RouterOS; b != nil {
		user, err := check("RouterOS", b, confstore.CredRouterOS, true)
		if err != nil {
			return p, err
		}
		transport := strings.TrimSpace(b.Option)
		if transport == "" {
			transport = routerOSAPISSL
		}
		if transport != routerOSAPISSL && transport != routerOSREST {
			return p, decisionErr(http.StatusBadRequest, "RouterOS: transporte %q inválido (api-ssl ou rest)", transport)
		}
		p.save.RouterOS = &config.RouterOSCredential{User: user, Password: secretOrZero(b.Secret), Transport: transport}
	}
	if monitored && p.save.SNMP == nil {
		return p, decisionErr(http.StatusBadRequest, "com Monitorar, informe a credencial SNMP do device: sem ela ele não vai ao LibreNMS nem ao Netdisco (R7)")
	}
	keep := p.kinds()
	for _, s := range stored {
		if !slices.Contains(keep, s.Kind) {
			p.remove = append(p.remove, s.Kind)
		}
	}
	return p, nil
}

func secretLabel(kind string) string {
	if kind == confstore.CredSNMP {
		return "comunidade"
	}
	return "senha"
}

// secretOrZero: em branco, o Save mantém o segredo guardado.
func secretOrZero(v string) config.Secret {
	if v == "" {
		return config.Secret{}
	}
	return config.NewSecret(v)
}

// storedProfile converte o resumo guardado para a página, sem segredo.
func storedProfile(sum []confstore.CredentialSummary) portal.StoredCreds {
	var p portal.StoredCreds
	for _, s := range sum {
		b := &portal.StoredBlock{User: s.Username, Option: s.Version}
		switch s.Kind {
		case confstore.CredSNMP:
			p.SNMP = b
		case confstore.CredSSH:
			p.SSH = b
		case confstore.CredTelnet:
			p.Telnet = b
		case confstore.CredRouterOS:
			p.RouterOS = b
		}
	}
	return p
}

// storedCreds lê o resumo das credenciais do cadastro id (nenhuma sem o
// serviço de credenciais).
func (g *registry) storedCreds(ctx context.Context, id int64) ([]confstore.CredentialSummary, error) {
	if g.creds == nil || id == 0 {
		return nil, nil
	}
	sum, err := g.creds.Summary(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("ler credenciais do cadastro #%d: %w", id, err)
	}
	return sum, nil
}

// planDeviceCreds confere as credenciais do formulário para o cadastro id
// (0: novo).
func (g *registry) planDeviceCreds(ctx context.Context, id int64, in portal.DeviceInput) (credPlan, error) {
	stored, err := g.storedCreds(ctx, id)
	if err != nil {
		return credPlan{}, err
	}
	p, err := planCreds(in.Creds, stored, in.Monitored)
	if err != nil {
		return p, err
	}
	if g.creds == nil && !p.empty() {
		return p, decisionErr(http.StatusServiceUnavailable, "credenciais indisponíveis: o serviço subiu sem a chave mestra (palantir secret init-key)")
	}
	return p, nil
}

// saveCreds grava o plano das credenciais do cadastro id (só em apply).
func (g *registry) saveCreds(ctx context.Context, id int64, p credPlan, user string) error {
	if p.empty() {
		return nil
	}
	if err := g.creds.Save(ctx, id, p.save, user); err != nil {
		return fmt.Errorf("gravar credenciais do cadastro #%d: %w", id, err)
	}
	for _, kind := range p.remove {
		if err := g.creds.Remove(ctx, id, kind, user); err != nil {
			return fmt.Errorf("tirar a credencial %s do cadastro #%d: %w", kind, id, err)
		}
	}
	g.log.InfoContext(ctx, "credenciais do device gravadas pelo portal", "usuario", user, "cadastro", id,
		"tipos", strings.Join(p.kinds(), ","), "removidos", strings.Join(p.remove, ","))
	return nil
}
