package provision

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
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

// DiscoverRequested é o netdisco_job do inventário quando o Palantir pediu
// o discover nesta tentativa e ainda não o viu na fila do Netdisco.
const DiscoverRequested = "pedido"

// maxJobLog limita o trecho do log do job do Netdisco nos motivos.
const maxJobLog = 200

// watchDiscover confere o último discover do device ainda desconhecido do
// Netdisco. Na fila ou rodando: não pede outro (e o device que já estava
// bloqueado por um discover sem sucesso continua bloqueado, sem trocar de
// estado a cada tentativa). Terminado: se o Palantir já o tinha pedido
// nesta sequência de tentativas, o Netdisco não conseguiu descobrir; abre a
// pendência e devolve o motivo (o discover é pedido de novo). Um discover
// terminado de antes da sequência (device removido e de volta, IP de outro
// device) só faz pedir outro. Erro ao ler a fila não impede o
// provisionamento.
func (s *Service) watchDiscover(ctx context.Context, netboxID int, t target, dec *Decision) (status string, blocked []string, err error) {
	w, ok := s.Topology.(DiscoverWatcher)
	if !ok || !t.netdiscoIP.IsValid() {
		return s.requested(dec), nil, nil
	}
	prevState, prevJob, perr := s.lastInventory(ctx, netboxID)
	if perr != nil {
		s.Log.WarnContext(ctx, "inventário não lido; discover conferido sem o histórico", "device", t.name, "erro", perr.Error())
	}
	status, jobLog, rerr := w.LastDiscover(ctx, t.netdiscoIP)
	if rerr != nil {
		s.Log.WarnContext(ctx, "fila do netdisco não lida; discover pedido sem conferir", "device", t.name, "erro", rerr.Error())
		return s.requested(dec), nil, nil
	}
	switch strings.ToLower(status) {
	case "":
		return s.requested(dec), nil, nil
	case "queued", "running":
		dec.Actions = slices.DeleteFunc(dec.Actions, func(a Action) bool { return a == Action{Netdisco, ActionDiscover} })
		if prevState == StateBlocked && prevJob != "" {
			return status, []string{"netdisco: novo discover na fila (" + status + "); o anterior terminou sem descobrir o device"}, nil
		}
		return status, nil, nil
	}
	if s.Inventory != nil && perr == nil && prevJob == "" {
		// Discover de antes desta sequência: pede de novo, sem pendência.
		return s.requested(dec), nil, nil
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

// lastInventory lê o que a última tentativa gravou; sem inventário, vazio.
func (s *Service) lastInventory(ctx context.Context, netboxID int) (state, netdiscoJob string, err error) {
	if s.Inventory == nil {
		return "", "", nil
	}
	return s.Inventory.LastInventory(ctx, netboxID)
}

// requested marca, para o inventário, o discover pedido nesta tentativa.
func (s *Service) requested(dec *Decision) string {
	if s.Mode == model.Apply && slices.Contains(dec.Actions, Action{Netdisco, ActionDiscover}) {
		return DiscoverRequested
	}
	return ""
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
