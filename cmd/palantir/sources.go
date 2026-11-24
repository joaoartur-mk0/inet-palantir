package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/librenms"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netdisco"
)

// sourceClients reúne os clientes das ferramentas, criados uma vez a partir
// da configuração (limites de concorrência e timeout, R12).
type sourceClients struct {
	netbox   *netbox.Store
	netdisco *netdisco.Client
	librenms *librenms.Client
}

// clientRole diz quem usa os clientes: o serve ou um comando manual.
type clientRole int

const (
	roleServe clientRole = iota
	roleCLI
)

func newSourceClients(cfg *config.Config, log *slog.Logger, role clientRole) (*sourceClients, error) {
	nb, err := netbox.NewStore(cfg.NetBox.URL, cfg.NetBox.API, cfg.Secrets.NetBoxToken, log.With("source", "netbox"))
	if err != nil {
		return nil, err
	}
	nd, err := netdisco.NewClient(cfg.Netdisco.URL, cfg.Netdisco.API, netdiscoCredentials(cfg, log, role))
	if err != nil {
		return nil, err
	}
	ln, err := librenms.NewClient(cfg.LibreNMS.URL, cfg.LibreNMS.API, cfg.Secrets.LibreNMSToken)
	if err != nil {
		return nil, err
	}
	return &sourceClients{netbox: nb, netdisco: nd, librenms: ln}, nil
}

// netdiscoCredentials escolhe a credencial do Netdisco. Com login, os
// comandos manuais usam netdisco_cli_username, se houver: um login com o
// mesmo usuário do serve pode invalidar a chave dele.
func netdiscoCredentials(cfg *config.Config, log *slog.Logger, role clientRole) netdisco.Credentials {
	s := cfg.Secrets
	if cfg.Netdisco.Auth != config.NetdiscoAuthLogin {
		return netdisco.Credentials{Token: s.NetdiscoToken}
	}
	if role == roleCLI {
		if u := s.NetdiscoCLIUsername.Reveal(); u != "" {
			return netdisco.Credentials{Username: u, Password: s.NetdiscoCLIPassword}
		}
		log.Warn("netdisco: sem netdisco_cli_username, o comando usa o mesmo usuário do serve e pode derrubar a chave dele")
	}
	return netdisco.Credentials{Username: s.NetdiscoUsername.Reveal(), Password: s.NetdiscoPassword}
}

func (c *sourceClients) netdiscoObserver(cfg *config.Config, log *slog.Logger) *netdisco.Observer {
	return netdisco.NewObserver(c.netdisco, cfg.Netdisco.Concurrency, cfg.Concurrency.PerDeviceTimeout, log.With("source", "netdisco"))
}

func (c *sourceClients) librenmsObserver(cfg *config.Config, log *slog.Logger) *librenms.Observer {
	return librenms.NewObserver(c.librenms, cfg.LibreNMS.Concurrency, cfg.Concurrency.PerDeviceTimeout, log.With("source", "librenms"))
}

// observed é o resultado de observeSources: as observações das fontes que
// responderam e as que falharam, na ordem pedida.
type observed struct {
	obs         []*model.Observation
	failed      []error             // "<fonte>: <erro>"
	unavailable []model.SourceError // as mesmas falhas, para View.Unavailable
}

// err junta as falhas das fontes (errSourceFailed), ou nil.
func (o observed) err() error {
	if len(o.failed) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", errSourceFailed, errors.Join(o.failed...))
}

// observeSources lê as fontes pedidas ao mesmo tempo: são independentes e
// cada uma tem seus limites (R12); o prazo do ctx vale para a mais lenta.
func observeSources(ctx context.Context, names []string, observers map[string]sources.Observer, scope sources.Scope) observed {
	results := make([]*model.Observation, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Go(func() {
			results[i], errs[i] = observers[n].Observe(ctx, scope)
		})
	}
	wg.Wait()
	var out observed
	for i, n := range names {
		if errs[i] != nil {
			out.failed = append(out.failed, fmt.Errorf("%s: %w", n, errs[i]))
			out.unavailable = append(out.unavailable, model.SourceError{Source: model.Origin(n), Error: errs[i].Error()})
			continue
		}
		out.obs = append(out.obs, results[i])
	}
	return out
}
