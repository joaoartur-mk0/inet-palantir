package provision

import (
	"context"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// resolvingTopology é o Netdisco com alias e contagem de portas
// (verificação severa, ADR 0010).
type resolvingTopology struct {
	topology
	alias map[netip.Addr]netip.Addr // IP de interface → IP canônico
	ports map[netip.Addr]int
}

func (r resolvingTopology) Canonical(ctx context.Context, ip netip.Addr) (netip.Addr, string, error) {
	if ok, _ := r.w.Known(ctx, ip); ok {
		return ip, "", nil
	}
	if c, ok := r.alias[ip]; ok && r.w.nd[c] {
		return c, "dev-" + c.String(), nil
	}
	return netip.Addr{}, "", nil
}

func (r resolvingTopology) PortCount(_ context.Context, ip netip.Addr) (int, error) {
	n, ok := r.ports[ip]
	if !ok {
		return 24, nil
	}
	return n, nil
}

// O Netdisco conhece o device por outro IP (o de gerência é alias de uma
// interface): o Palantir grava o IP canônico e não pede discover, que o
// Netdisco nunca transformaria em device novo.
func TestR0_AliasNaoPedeDiscoverSemFim(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	canon := netip.MustParseAddr("192.0.2.99")
	w.nd[canon] = true
	svc, inv := inventoried(w)
	svc.Topology = resolvingTopology{topology: topology{w}, alias: map[netip.Addr]netip.Addr{deviceOK().MgmtIP: canon}}

	for range 2 {
		_, err := svc.Provision(t.Context(), 42, nil)
		require.NoError(t, err)
	}
	assert.NotContains(t, w.calls, "netdisco.EnsureDiscovered", "nenhum discover para o alias")
	assert.False(t, w.nd[deviceOK().MgmtIP], "o alias não vira device")
	assert.Equal(t, canon, w.devices[42].IDs.NetdiscoIP, "netdisco_ip passa a ser o IP canônico")
	assert.True(t, inv.rows[42].NetdiscoKnown)
	assert.NotContains(t, w.pending, PendingNetdiscoOtherDevice+"|netbox-device:42")
}

// O IP é alias de um device que é OUTRO device do NetBox: conflito,
// bloqueado com pendência, sem discover nem vínculo errado.
func TestR0_AliasDeOutroDeviceBloqueia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	canon := netip.MustParseAddr("192.0.2.99")
	w.devices[77] = with(func(d *model.Device) { d.Name, d.MgmtIP, d.IDs.NetBox = "RB-OUTRO", canon, 77 })
	w.nd[canon] = true
	svc, inv := inventoried(w)
	svc.Topology = resolvingTopology{topology: topology{w}, alias: map[netip.Addr]netip.Addr{deviceOK().MgmtIP: canon}}

	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingNetdiscoOtherDevice+"|netbox-device:42")
	assert.Equal(t, StateBlocked, inv.rows[42].State)
	assert.Contains(t, inv.rows[42].Reasons[len(inv.rows[42].Reasons)-1], "alias do device")
	assert.False(t, w.devices[42].IDs.NetdiscoIP.IsValid(), "não liga ao device de outro")
}

// Descoberto sem nenhuma porta: a topologia ficaria vazia em silêncio;
// vira bloqueado com pendência até o Netdisco ler as portas.
func TestR0_NetdiscoSemPortasBloqueia(t *testing.T) {
	w := newWorld(t, model.Apply)
	w.devices[42] = deviceOK()
	ip := deviceOK().MgmtIP
	w.nd[ip] = true
	w.libre[101] = false
	w.libreIP[ip] = 101
	svc, inv := inventoried(w)
	topo := resolvingTopology{topology: topology{w}, ports: map[netip.Addr]int{ip: 0}}
	svc.Topology = topo

	_, err := svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	require.Contains(t, w.pending, PendingNetdiscoNoPorts+"|netbox-device:42")
	assert.Equal(t, StateBlocked, inv.rows[42].State)

	topo.ports[ip] = 12
	_, err = svc.Provision(t.Context(), 42, nil)
	require.NoError(t, err)
	assert.NotContains(t, w.pending, PendingNetdiscoNoPorts+"|netbox-device:42", "fecha quando as portas aparecem")
	assert.Equal(t, StateProvisioned, inv.rows[42].State)
}

// Um device que a ferramenta lista, mas cujo detalhe falhou na leitura do
// ciclo (R11), continua presente: a sincronização não pede de novo o que
// já está lá.
func TestR0_NetdiscoPresencaPelaListagem(t *testing.T) {
	d := *deviceOK()
	nb := []model.Device{d}
	libre := &model.Observation{Listed: []model.Listed{{IP: d.MgmtIP, LibreNMS: 101}}}
	nd := &model.Observation{Listed: []model.Listed{{IP: d.MgmtIP}}, Failures: []model.Failure{{Device: d.Name, Error: "timeout"}}}
	assert.Empty(t, Sweep(nb, libre, nd), "listado nas duas ferramentas: nada falta")

	nd.Listed = nil
	m := Sweep(nb, libre, nd)
	require.Len(t, m, 1)
	assert.True(t, m[0].Netdisco, "fora da listagem do Netdisco: falta lá")
	assert.False(t, m[0].LibreNMS)
}
