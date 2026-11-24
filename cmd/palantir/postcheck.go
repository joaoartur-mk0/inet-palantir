package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netdisco"
)

// inspector lê o device recém-provisionado nas duas fontes, com os mesmos
// observadores do collect, e conta interfaces e divergências (R9).
type inspector struct {
	cfg     *config.Config
	clients *sourceClients
	log     *slog.Logger
}

func (i inspector) Inspect(ctx context.Context, d model.Device, _ int) (provision.Inspection, error) {
	var in provision.Inspection
	if !d.MgmtIP.IsValid() {
		return in, fmt.Errorf("device %s sem IP de gerência", d.Name)
	}
	observers := map[string]sources.Observer{
		sourceNetdisco: i.clients.netdiscoObserver(i.cfg, i.log),
		sourceLibreNMS: i.clients.librenmsObserver(i.cfg, i.log),
	}
	// O Netdisco conhece o device pelo netdisco_ip, se houver.
	ndIP := d.MgmtIP
	if d.IDs.NetdiscoIP.IsValid() {
		ndIP = d.IDs.NetdiscoIP
	}
	// Cada fonte pelo IP com que conhece o device.
	ol := observeSources(ctx, []string{sourceLibreNMS}, observers, sources.Scope{Devices: []string{d.MgmtIP.String()}})
	on := observeSources(ctx, []string{sourceNetdisco}, observers, sources.Scope{Devices: []string{ndIP.String()}})
	o := observed{obs: append(ol.obs, on.obs...), unavailable: append(ol.unavailable, on.unavailable...)}
	for _, obs := range o.obs {
		switch obs.Source {
		case model.OriginLibreNMS:
			in.LibreNMSPorts = len(obs.Interfaces)
		case model.OriginNetdisco:
			in.NetdiscoPorts = len(obs.Interfaces)
		}
	}
	for _, u := range o.unavailable {
		in.Unavailable = append(in.Unavailable, string(u.Source))
	}
	in.Divergences = len(normalize.Merge(o.obs...).Divergences)

	known, err := i.clients.netdisco.Known(ctx, ndIP)
	if err != nil {
		return in, fmt.Errorf("ler o device no netdisco: %w", err)
	}
	in.NetdiscoKnown = known
	if !known {
		jobs, err := i.clients.netdisco.Jobs(ctx, netdisco.ActionDiscover, ndIP, 1)
		if err != nil {
			return in, fmt.Errorf("ler a fila do netdisco: %w", err)
		}
		if len(jobs) > 0 {
			in.DiscoverStatus = string(jobs[0].Status)
		}
	}
	return in, nil
}
