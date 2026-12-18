package provision

import (
	"context"
	"net/netip"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netdisco"
)

// NetdiscoRegistry é o TopologyRegistry sobre o cliente do Netdisco (M3.4).
type NetdiscoRegistry struct{ C *netdisco.Client }

var _ TopologyRegistry = NetdiscoRegistry{}

// Known informa se o Netdisco já conhece o device.
func (n NetdiscoRegistry) Known(ctx context.Context, ip netip.Addr) (bool, error) {
	return n.C.Known(ctx, ip)
}

// EnsureDiscovered pede a descoberta do device (job discover).
func (n NetdiscoRegistry) EnsureDiscovered(ctx context.Context, ip netip.Addr, mode model.Mode) error {
	return n.C.QueueJob(ctx, netdisco.ActionDiscover, ip, mode)
}

// RemovePending informa se o último delete do device ainda não rodou.
func (n NetdiscoRegistry) RemovePending(ctx context.Context, ip netip.Addr) (bool, error) {
	for _, st := range []string{"queued", "running"} {
		ok, err := n.C.HasJob(ctx, netdisco.ActionDelete, ip, st)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// Remove pede a remoção do device (job delete), só depois da carência (R8).
func (n NetdiscoRegistry) Remove(ctx context.Context, ip netip.Addr, mode model.Mode) error {
	return n.C.QueueJob(ctx, netdisco.ActionDelete, ip, mode)
}

var _ DiscoverWatcher = NetdiscoRegistry{}

// LastDiscover devolve o status e o log do discover mais recente do device.
func (n NetdiscoRegistry) LastDiscover(ctx context.Context, ip netip.Addr) (status, log string, err error) {
	job, err := n.C.LatestJob(ctx, netdisco.ActionDiscover, ip)
	if err != nil || job == nil {
		return "", "", err
	}
	return string(job.Status), string(job.Log), nil
}

var (
	_ TopologyResolver = NetdiscoRegistry{}
	_ PortCounter      = NetdiscoRegistry{}
)

// Canonical acha o device do Netdisco pelo IP canônico ou por um alias.
func (n NetdiscoRegistry) Canonical(ctx context.Context, ip netip.Addr) (netip.Addr, string, error) {
	return n.C.Canonical(ctx, ip)
}

// PortCount conta as portas do device no Netdisco.
func (n NetdiscoRegistry) PortCount(ctx context.Context, ip netip.Addr) (int, error) {
	return n.C.PortCount(ctx, ip)
}
