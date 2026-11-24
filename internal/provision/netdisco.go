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

// Remove pede a remoção do device (job delete), só depois da carência (R8).
func (n NetdiscoRegistry) Remove(ctx context.Context, ip netip.Addr, mode model.Mode) error {
	return n.C.QueueJob(ctx, netdisco.ActionDelete, ip, mode)
}
