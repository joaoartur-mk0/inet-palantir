package provision

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Estados do inventário de provisionamento (device_inventory.state, M4.11).
const (
	StateProvisioned = "provisionado"   // no LibreNMS (ativo) e no Netdisco
	StateWaiting     = "aguardando"     // pedido; falta a ferramenta confirmar
	StateDryRun      = "dry_run"        // pronto, mas modes.provision em dry-run
	StateFailed      = "falhou"         // a última tentativa deu erro
	StateBlocked     = "bloqueado"      // falta pré-requisito (R7) ou a ferramenta recusou
	StateUnmonitored = "nao_monitorado" // sem a tag monitorar (escolha do cadastro)
	StateInactive    = "inativo"        // status fora de active e decommissioning
	StateLeaving     = "saindo"         // decommissioning (R8)
	StateDeleted     = "excluido"       // excluído do NetBox
)

// Retryable diz se o estado volta para o provision_retry.
func Retryable(state string) bool { return state == StateWaiting || state == StateFailed }

// Inventory é a linha do device no inventário.
type Inventory struct {
	NetBoxID      int
	Name          string
	IP            netip.Addr
	Platform      string
	Status        string // status no NetBox
	Monitored     bool   // tag monitorar
	State         string
	Reasons       []string
	LibreNMS      LibreNMSState
	LibreNMSID    int
	NetdiscoKnown bool
	Mode          model.Mode
	// Attempted: veio de um provision_device (conta como tentativa).
	Attempted bool
}

// InventoryChange é o que a gravação do inventário encontrou.
type InventoryChange struct {
	// Previous é o estado anterior; vazio para device novo no inventário.
	Previous string
	// Attempts são as tentativas seguidas sem chegar a provisionado.
	Attempts int
}

// InventoryStore guarda o inventário de provisionamento (banco do Palantir,
// não gravação externa: vale também em dry-run).
type InventoryStore interface {
	SaveInventory(ctx context.Context, inv Inventory) (InventoryChange, error)
}

// String é a situação no LibreNMS como vai para o inventário.
func (s LibreNMSState) String() string {
	switch s {
	case LibreNMSActive:
		return "ativo"
	case LibreNMSDisabled:
		return "desativado"
	}
	return "ausente"
}

// classify calcula o estado do device a partir do que o provision_device
// viu e fez. d nil: excluído. blocked são os motivos de não provisionar
// (R7 e recusas); failures, os erros da execução.
func classify(d *model.Device, libre LibreNMSState, ndKnown bool, blocked, failures []string, mode model.Mode) (string, []string) {
	switch {
	case d == nil:
		return StateDeleted, nil
	case d.Status == StatusDecommissioning:
		return StateLeaving, nil
	case d.Status != StatusActive:
		return StateInactive, []string{"status " + cmp.Or(d.Status, "vazio") + " no NetBox"}
	case !slices.Contains(d.Tags, model.TagMonitor):
		return StateUnmonitored, nil
	}
	if miss := Prerequisites(*d); len(miss) > 0 {
		return StateBlocked, miss
	}
	if libre == LibreNMSActive && ndKnown {
		return StateProvisioned, nil
	}
	var missing []string
	if libre != LibreNMSActive {
		missing = append(missing, "LibreNMS: "+libre.String())
	}
	if !ndKnown {
		missing = append(missing, "Netdisco: ainda não descobriu")
	}
	switch {
	case len(failures) > 0:
		return StateFailed, append(slices.Clone(failures), blocked...)
	case len(blocked) > 0:
		return StateBlocked, slices.Clone(blocked)
	case mode != model.Apply:
		return StateDryRun, append([]string{"modes.provision em dry-run"}, missing...)
	}
	return StateWaiting, missing
}

// inventoryOf monta a linha do device para o inventário.
func inventoryOf(netboxID int, name string, d *model.Device, libre LibreNMSState, libreID int, ndKnown bool, state string, reasons []string, mode model.Mode) Inventory {
	inv := Inventory{NetBoxID: netboxID, Name: name, State: state, Reasons: reasons, LibreNMS: libre, LibreNMSID: libreID,
		NetdiscoKnown: ndKnown, Mode: mode, Attempted: true}
	if d != nil {
		inv.IP, inv.Platform, inv.Status = d.MgmtIP, d.Platform, d.Status
		inv.Monitored = slices.Contains(d.Tags, model.TagMonitor)
		inv.LibreNMSID = cmp.Or(libreID, d.IDs.LibreNMS)
	}
	return inv
}

// saveInventory grava o estado calculado; falha só vai para o log: o
// inventário é derivado e o próximo provision_device ou ciclo o refaz.
func (s *Service) saveInventory(ctx context.Context, inv Inventory) {
	if s.Inventory == nil {
		return
	}
	ch, err := s.Inventory.SaveInventory(ctx, inv)
	if err != nil {
		s.Log.WarnContext(ctx, "inventário de provisionamento não gravado", "device", inv.Name, "erro", err.Error())
		return
	}
	if ch.Previous != inv.State {
		s.Log.InfoContext(ctx, "estado de provisionamento trocado", "device", inv.Name, "netbox_id", inv.NetBoxID,
			"de", cmp.Or(ch.Previous, "novo"), "para", inv.State, "tentativas", ch.Attempts)
	}
	if s.OnInventory != nil {
		s.OnInventory(ctx, inv, ch)
	}
}

// Observed é a situação que a varredura do ciclo completo vê de um device,
// sem chamar as ferramentas (Classify).
type Observed struct {
	Inventory
	// Overwrite: a varredura conhece a situação sozinha (nas duas
	// ferramentas, fora de active, sem os pré-requisitos). Sem ele, o
	// device falta numa ferramenta e fica o motivo do último
	// provision_device, se houver.
	Overwrite bool
}

// Classify calcula o inventário de toda a frota a partir do NetBox e das
// observações do ciclo (mesma identidade da Sweep), com o modo do
// provisionamento. É pura.
func Classify(nb []model.Device, libre, netdisco *model.Observation, mode model.Mode) []Observed {
	inLibre, inND := presence(libre, netdisco)
	var out []Observed
	for i := range nb {
		d := &nb[i]
		if d.IDs.NetBox <= 0 {
			continue
		}
		lst := LibreNMSAbsent
		if inLibre(*d) {
			lst = LibreNMSActive
		}
		nd := inND(*d)
		state, reasons := classify(d, lst, nd, nil, nil, mode)
		o := Observed{Inventory: inventoryOf(d.IDs.NetBox, d.Name, d, lst, 0, nd, state, reasons, mode)}
		o.Attempted = false
		// Falta numa ferramenta: a Sweep põe na fila, e o provision_device
		// diz o porquê; o resto a varredura conhece sozinha.
		o.Overwrite = state != StateWaiting && state != StateDryRun
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Observed) int { return cmp.Compare(a.NetBoxID, b.NetBoxID) })
	return out
}

// presence monta as buscas de presença nas observações das ferramentas,
// com a identidade do provisionamento (Sweep).
func presence(libre, netdisco *model.Observation) (inLibre, inND func(model.Device) bool) {
	libreIDs := map[int]bool{}
	libreIPs := map[netip.Addr]bool{}
	if libre != nil {
		for _, d := range libre.Devices {
			if d.IDs.LibreNMS > 0 {
				libreIDs[d.IDs.LibreNMS] = true
			}
			if d.MgmtIP.IsValid() {
				libreIPs[d.MgmtIP] = true
			}
		}
	}
	ndIPs := map[netip.Addr]bool{}
	if netdisco != nil {
		for _, d := range netdisco.Devices {
			if d.MgmtIP.IsValid() {
				ndIPs[d.MgmtIP] = true
			}
		}
		for _, ip := range netdisco.IPs {
			ndIPs[ip.Address.Addr()] = true
		}
	}
	inLibre = func(d model.Device) bool {
		if d.IDs.LibreNMS > 0 {
			return libreIDs[d.IDs.LibreNMS]
		}
		return libreIPs[d.MgmtIP]
	}
	inND = func(d model.Device) bool { return ndIPs[cmp.Or(d.IDs.NetdiscoIP, d.MgmtIP)] }
	return inLibre, inND
}

// SaveInventory grava a linha do provision_device.
func (r StoreRecorder) SaveInventory(ctx context.Context, inv Inventory) (InventoryChange, error) {
	id, err := int32Of(inv.NetBoxID)
	if err != nil {
		return InventoryChange{}, err
	}
	row, err := r.Q.SaveDeviceInventory(ctx, store.SaveDeviceInventoryParams{
		NetboxID: id, Name: inv.Name, PrimaryIp: addrPtr(inv.IP), Platform: inv.Platform, NetboxStatus: inv.Status,
		Monitored: inv.Monitored, State: inv.State, Reasons: nonNil(inv.Reasons), Librenms: inv.LibreNMS.String(),
		LibrenmsID: ptr32(inv.LibreNMSID), NetdiscoKnown: inv.NetdiscoKnown, Mode: string(inv.Mode), Attempted: inv.Attempted,
	})
	if err != nil {
		return InventoryChange{}, fmt.Errorf("inventário do device %d: %w", inv.NetBoxID, err)
	}
	return InventoryChange{Previous: row.PreviousState, Attempts: int(row.Attempts)}, nil
}

// ObserveInventory grava a situação vista pela varredura.
func (r StoreRecorder) ObserveInventory(ctx context.Context, o Observed) error {
	id, err := int32Of(o.NetBoxID)
	if err != nil {
		return err
	}
	err = r.Q.ObserveDeviceInventory(ctx, store.ObserveDeviceInventoryParams{
		NetboxID: id, Name: o.Name, PrimaryIp: addrPtr(o.IP), Platform: o.Platform, NetboxStatus: o.Status,
		Monitored: o.Monitored, State: o.State, Reasons: nonNil(o.Reasons), Librenms: o.LibreNMS.String(),
		LibrenmsID: ptr32(o.LibreNMSID), NetdiscoKnown: o.NetdiscoKnown, Overwrite: o.Overwrite,
	})
	if err != nil {
		return fmt.Errorf("inventário do device %d: %w", o.NetBoxID, err)
	}
	return nil
}

func addrPtr(a netip.Addr) *netip.Addr {
	if !a.IsValid() {
		return nil
	}
	return &a
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
