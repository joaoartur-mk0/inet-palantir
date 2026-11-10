package main

import (
	"log/slog"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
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

func newSourceClients(cfg *config.Config, log *slog.Logger) (*sourceClients, error) {
	nb, err := netbox.NewStore(cfg.NetBox.URL, cfg.NetBox.API, cfg.Secrets.NetBoxToken, log.With("source", "netbox"))
	if err != nil {
		return nil, err
	}
	nd, err := netdisco.NewClient(cfg.Netdisco.URL, cfg.Netdisco.API, cfg.Secrets.NetdiscoToken)
	if err != nil {
		return nil, err
	}
	ln, err := librenms.NewClient(cfg.LibreNMS.URL, cfg.LibreNMS.API, cfg.Secrets.LibreNMSToken)
	if err != nil {
		return nil, err
	}
	return &sourceClients{netbox: nb, netdisco: nd, librenms: ln}, nil
}

func (c *sourceClients) netdiscoObserver(cfg *config.Config, log *slog.Logger) *netdisco.Observer {
	return netdisco.NewObserver(c.netdisco, cfg.Netdisco.Concurrency, cfg.Concurrency.PerDeviceTimeout, log.With("source", "netdisco"))
}

func (c *sourceClients) librenmsObserver(cfg *config.Config, log *slog.Logger) *librenms.Observer {
	return librenms.NewObserver(c.librenms, cfg.LibreNMS.Concurrency, cfg.Concurrency.PerDeviceTimeout, log.With("source", "librenms"))
}
