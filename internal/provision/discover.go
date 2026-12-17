package provision

import (
	"context"
	"fmt"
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

// TopologyResolver acha o device do Netdisco pelo IP canônico ou por um
// alias (verificação severa, ADR 0010). Opcional: sem ele, vale Known.
type TopologyResolver interface {
	Canonical(ctx context.Context, ip netip.Addr) (canonical netip.Addr, name string, err error)
}

// PortCounter conta as portas que o Netdisco descobriu no device.
type PortCounter interface {
	PortCount(ctx context.Context, ip netip.Addr) (int, error)
}

// PendingNetdiscoOtherDevice: o IP do device é, no Netdisco, alias de
// outro device do NetBox; um discover não criaria o device (R9).
const PendingNetdiscoOtherDevice = "provision_netdisco_ip_de_outro_device"

// PendingNetdiscoNoPorts: o Netdisco conhece o device, mas sem nenhuma
// porta (SNMP parcial: view restrita, ifTable vazia); a topologia dele
// fica vazia.
const PendingNetdiscoNoPorts = "provision_netdisco_sem_portas"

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

// verifyNetdisco é a verificação severa do device que o Netdisco conhece
// (ADR 0010). Pelo alias: o IP canônico é de outro device do NetBox
// (conflito, sem discover, que não criaria nada) ou passa a ser o
// netdisco_ip deste. Depois, o device precisa ter portas. Devolve os
// motivos de bloqueio e o IP canônico a gravar (inválido se não muda).
func (s *Service) verifyNetdisco(ctx context.Context, netboxID int, t target, cur Current) (blocked []string, learn netip.Addr, conflict bool, err error) {
	canon := cur.NetdiscoIP
	if !canon.IsValid() {
		canon = t.netdiscoIP
	}
	key := pendingKey(netboxID)
	if canon != t.netdiscoIP {
		ids, err := s.NetBox.DevicesWithIP(ctx, canon)
		if err != nil {
			return nil, netip.Addr{}, false, fmt.Errorf("procurar o IP %s no netbox: %w", canon, err)
		}
		if other := slices.DeleteFunc(slices.Clone(ids), func(id int) bool { return id == netboxID }); len(other) > 0 {
			why := fmt.Sprintf("netdisco: o IP %s é alias do device de IP %s, que é o device %d do NetBox; o Netdisco não cria outro device para um alias", t.netdiscoIP, canon, other[0])
			detail := map[string]any{"device": t.name, "netbox_id": netboxID, "ip": t.netdiscoIP.String(), "canonico": canon.String(), "outro_netbox_id": other[0]}
			if err := s.Rec.OpenPending(ctx, PendingNetdiscoOtherDevice, key, detail); err != nil {
				return nil, netip.Addr{}, false, err
			}
			s.Log.WarnContext(ctx, "IP do device é alias de outro device no netdisco", "device", t.name, "ip", t.netdiscoIP.String(), "canonico", canon.String())
			return []string{why}, netip.Addr{}, true, nil
		}
		learn = canon
		s.Log.InfoContext(ctx, "netdisco conhece o device por outro IP", "device", t.name, "ip", t.netdiscoIP.String(), "canonico", canon.String())
	}
	if err := s.Rec.ResolvePending(ctx, PendingNetdiscoOtherDevice, key); err != nil {
		return nil, netip.Addr{}, false, err
	}
	pc, ok := s.Topology.(PortCounter)
	if !ok {
		return nil, learn, false, nil
	}
	n, err := pc.PortCount(ctx, canon)
	if err != nil {
		return nil, learn, false, fmt.Errorf("ler as portas do device no netdisco: %w", err)
	}
	if n == 0 {
		why := fmt.Sprintf("netdisco: o device (IP %s) foi descoberto sem nenhuma porta; confira se a view SNMP do equipamento libera a ifTable para o IP do Netdisco", canon)
		if err := s.Rec.OpenPending(ctx, PendingNetdiscoNoPorts, key, map[string]any{"device": t.name, "netbox_id": netboxID, "ip": canon.String()}); err != nil {
			return nil, learn, false, err
		}
		s.Log.WarnContext(ctx, "device sem portas no netdisco", "device", t.name, "ip", canon.String())
		return []string{why}, learn, false, nil
	}
	return nil, learn, false, s.Rec.ResolvePending(ctx, PendingNetdiscoNoPorts, key)
}
