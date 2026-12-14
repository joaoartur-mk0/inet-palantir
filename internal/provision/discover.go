package provision

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"
)

// PendingNetdiscoNotDiscovered é o kind da pendência de device cujo
// discover terminou na fila do Netdisco sem ele passar a conhecer o
// device (SNMP sem resposta, ACL, device_auth do Netdisco). O
// provision_retry pede de novo; a pendência fecha quando o Netdisco o
// conhece (M4.11).
const PendingNetdiscoNotDiscovered = "provision_netdisco_nao_descobriu"

// DiscoverWatcher lê o último discover do device na fila do Netdisco. É
// opcional no TopologyRegistry: sem ele, o discover é pedido sem conferir.
type DiscoverWatcher interface {
	LastDiscover(ctx context.Context, ip netip.Addr) (status, log string, err error)
}

// maxJobLog limita o trecho do log do job do Netdisco nos motivos.
const maxJobLog = 200

// watchDiscover confere o último discover do device ainda desconhecido do
// Netdisco. Na fila ou rodando: não pede outro. Terminado: o Netdisco não
// conseguiu descobrir; abre a pendência e devolve o motivo (o discover é
// pedido de novo). Erro ao ler a fila não impede o provisionamento.
func (s *Service) watchDiscover(ctx context.Context, netboxID int, t target, dec *Decision) (status string, blocked []string, err error) {
	w, ok := s.Topology.(DiscoverWatcher)
	if !ok || !t.netdiscoIP.IsValid() {
		return "", nil, nil
	}
	status, jobLog, rerr := w.LastDiscover(ctx, t.netdiscoIP)
	if rerr != nil {
		s.Log.WarnContext(ctx, "fila do netdisco não lida; discover pedido sem conferir", "device", t.name, "erro", rerr.Error())
		return "", nil, nil
	}
	switch strings.ToLower(status) {
	case "":
		return "", nil, nil
	case "queued", "running":
		dec.Actions = slices.DeleteFunc(dec.Actions, func(a Action) bool { return a == Action{Netdisco, ActionDiscover} })
		return status, nil, nil
	}
	reason := "netdisco: o último discover terminou (" + status + ") sem descobrir o device"
	if jobLog = strings.TrimSpace(jobLog); jobLog != "" {
		reason += ": " + truncate(jobLog, maxJobLog)
	}
	detail := map[string]any{"device": t.name, "netbox_id": netboxID, "ip": t.netdiscoIP.String(), "status": status, "log": truncate(jobLog, maxJobLog)}
	if err := s.Rec.OpenPending(ctx, PendingNetdiscoNotDiscovered, pendingKey(netboxID), detail); err != nil {
		return status, nil, err
	}
	s.Log.WarnContext(ctx, "netdisco não descobriu o device", "device", t.name, "ip", t.netdiscoIP.String(), "status", status)
	return status, []string{reason}, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
