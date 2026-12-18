package provision

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// DefaultRetryMax é a maior espera padrão entre tentativas.
const DefaultRetryMax = 6 * time.Hour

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

// RetryDelay é a espera até a próxima tentativa de um device que ainda não
// chegou às duas ferramentas, depois de attempts tentativas seguidas: 5 min,
// 15 min, 1 h e depois max (provision.retry_max), sem limite de tentativas.
func RetryDelay(attempts int, maxDelay time.Duration) time.Duration {
	steps := []time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour}
	d := maxDelay
	if attempts >= 1 && attempts <= len(steps) {
		d = steps[attempts-1]
	}
	return min(d, maxDelay)
}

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
	// NetdiscoJob é o status do último discover do device no Netdisco
	// (ou DiscoverRequested, quando o Palantir acabou de pedi-lo), enquanto
	// ele ainda não conhece o device; vazio quando conhece.
	NetdiscoJob string
	Mode        model.Mode
	// Attempted: veio de um provision_device (conta como tentativa).
	Attempted bool
	// Retry: o device volta no provision_retry (aguardando, falhou ou
	// bloqueado por uma ferramenta; não o bloqueado pelo R7, que espera
	// o cadastro mudar).
	Retry bool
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
	// ScheduleRetry agenda a próxima tentativa do device.
	ScheduleRetry(ctx context.Context, netboxID int, at time.Time) error
	// LastInventory devolve o estado e o netdisco_job gravados na última
	// tentativa (vazios para device fora do inventário).
	LastInventory(ctx context.Context, netboxID int) (state, netdiscoJob string, err error)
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
// (R7 e recusas); failures, os erros da execução. retry diz se o device
// volta no provision_retry.
func classify(d *model.Device, libre LibreNMSState, ndKnown bool, blocked, failures []string, mode model.Mode) (state string, reasons []string, retry bool) {
	state, reasons = classifyState(d, libre, ndKnown, blocked, failures, mode)
	switch state {
	case StateWaiting, StateFailed:
		retry = true
	case StateBlocked:
		retry = len(Prerequisites(*d)) == 0 // recusa de ferramenta, não falta de cadastro
	}
	return state, reasons, retry
}

func classifyState(d *model.Device, libre LibreNMSState, ndKnown bool, blocked, failures []string, mode model.Mode) (string, []string) {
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
	if libre == LibreNMSActive && ndKnown && len(blocked) == 0 && len(failures) == 0 {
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
	if inv.Retry && inv.Attempted {
		maxDelay := cmp.Or(s.RetryMax, DefaultRetryMax)
		at := s.now().Add(RetryDelay(ch.Attempts, maxDelay))
		if err := s.Inventory.ScheduleRetry(ctx, inv.NetBoxID, at); err != nil {
			s.Log.WarnContext(ctx, "próxima tentativa de provisionamento não agendada", "device", inv.Name, "erro", err.Error())
		}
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
		state, reasons, _ := classify(d, lst, nd, nil, nil, mode)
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
	if libre != nil {
		for _, l := range libre.Listed {
			if l.LibreNMS > 0 {
				libreIDs[l.LibreNMS] = true
			}
			if l.IP.IsValid() {
				libreIPs[l.IP] = true
			}
		}
	}
	ndIPs := map[netip.Addr]bool{}
	if netdisco != nil {
		for _, l := range netdisco.Listed {
			ndIPs[l.IP] = true
		}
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
		LibrenmsID: ptr32(inv.LibreNMSID), NetdiscoKnown: inv.NetdiscoKnown, NetdiscoJob: inv.NetdiscoJob, Mode: string(inv.Mode),
		Attempted: inv.Attempted,
	})
	if err != nil {
		return InventoryChange{}, fmt.Errorf("inventário do device %d: %w", inv.NetBoxID, err)
	}
	return InventoryChange{Previous: row.PreviousState, Attempts: int(row.Attempts)}, nil
}

// LastInventory devolve o estado e o netdisco_job gravados do device.
func (r StoreRecorder) LastInventory(ctx context.Context, netboxID int) (state, netdiscoJob string, err error) {
	id, err := int32Of(netboxID)
	if err != nil {
		return "", "", err
	}
	row, err := r.Q.GetDeviceInventory(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("inventário do device %d: %w", netboxID, err)
	}
	return row.State, row.NetdiscoJob, nil
}

// ScheduleRetry agenda a próxima tentativa do device.
func (r StoreRecorder) ScheduleRetry(ctx context.Context, netboxID int, at time.Time) error {
	id, err := int32Of(netboxID)
	if err != nil {
		return err
	}
	if err := r.Q.SetInventoryRetry(ctx, store.SetInventoryRetryParams{NetboxID: id, NextAttemptAt: pgtype.Timestamptz{Time: at, Valid: true}}); err != nil {
		return fmt.Errorf("agendar tentativa do device %d: %w", netboxID, err)
	}
	return nil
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

// problem diz se o estado pede atenção de alguém.
func problem(state string) bool { return state == StateFailed || state == StateBlocked }

// InventoryMessage é o aviso de uma troca de estado (Telegram): quando o
// device passa a falhar ou ficar bloqueado e quando volta a ficar bem. O
// primeiro cadastro é anunciado pelo post_provision_check. ok falso: a
// troca não é avisada.
func InventoryMessage(inv Inventory, ch InventoryChange) (string, bool) {
	if ch.Previous == inv.State {
		return "", false
	}
	var b strings.Builder
	switch {
	case problem(inv.State) && !problem(ch.Previous):
		fmt.Fprintf(&b, "Palantir: %s (%s) não foi provisionado: %s", inv.Name, addrText(inv.IP), inv.State)
		if ch.Attempts > 0 {
			fmt.Fprintf(&b, " (tentativa %d)", ch.Attempts)
		}
		b.WriteString(".\n")
		if len(inv.Reasons) > 0 {
			b.WriteString("Motivos: " + strings.Join(inv.Reasons, "; ") + ".\n")
		}
		if inv.Retry {
			b.WriteString("O Palantir tenta de novo sozinho; veja Provisionamento no portal.")
		} else {
			b.WriteString("Corrija o cadastro no NetBox ou no portal.")
		}
	case problem(ch.Previous) && (inv.State == StateProvisioned || inv.State == StateWaiting):
		fmt.Fprintf(&b, "Palantir: %s (%s) voltou a %s no provisionamento (antes: %s).", inv.Name, addrText(inv.IP), inv.State, ch.Previous)
	default:
		return "", false
	}
	return strings.TrimRight(b.String(), "\n"), true
}

func addrText(a netip.Addr) string {
	if !a.IsValid() {
		return "sem IP"
	}
	return a.String()
}
