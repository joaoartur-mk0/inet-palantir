// Package sources define as interfaces das fontes (desenvolvimento.md,
// seção 4.3). Os adaptadores ficam nos subpacotes netbox, netdisco e
// librenms.
package sources

import (
	"context"
	"net/netip"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

// Observer lê o que uma ferramenta de monitoramento vê da rede.
type Observer interface {
	Name() string
	Observe(ctx context.Context, scope Scope) (*model.Observation, error)
}

// IntendedStore é o estado pretendido, no NetBox. Toda gravação recebe Mode
// (R2), recusa campo protegido de objeto existente (R5, ADR 0006) e nunca
// apaga (R4). O registro no journal do device entra com o provisionamento
// (0.4).
type IntendedStore interface {
	Snapshot(ctx context.Context) (*model.Intended, error)
	Apply(ctx context.Context, plan model.Plan, mode model.Mode) (model.ApplyResult, error)
}

// Scope limita uma observação a alguns devices, por nome ou IP de gerência.
// Vazio: todos.
type Scope struct {
	Devices []string
}

// All informa se o escopo cobre todos os devices.
func (s Scope) All() bool { return len(s.Devices) == 0 }

// Match informa se o device (nome e IP de gerência) está no escopo. Nomes
// são comparados sem caixa e sem domínio (normalize.DeviceKey).
func (s Scope) Match(name string, ip netip.Addr) bool {
	if s.All() {
		return true
	}
	key := normalize.DeviceKey(name)
	for _, d := range s.Devices {
		if a, err := netip.ParseAddr(d); err == nil {
			if ip.IsValid() && a == ip {
				return true
			}
			continue
		}
		if key != "" && normalize.DeviceKey(d) == key {
			return true
		}
	}
	return false
}
