package provision

import (
	"context"
	"net/netip"
	"strings"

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
	jobs, err := n.C.Jobs(ctx, netdisco.ActionDelete, ip, 1)
	if err != nil || len(jobs) == 0 {
		return false, err
	}
	switch strings.ToLower(string(jobs[0].Status)) {
	case "queued", "running":
		return true, nil
	}
	return false, nil
}

// Remove pede a remoção do device (job delete), só depois da carência (R8).
func (n NetdiscoRegistry) Remove(ctx context.Context, ip netip.Addr, mode model.Mode) error {
	return n.C.QueueJob(ctx, netdisco.ActionDelete, ip, mode)
}
