package provision

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/librenms"
)

// PendingBlocked é o kind da pendência de device active que não pode ser
// provisionado (R7).
const PendingBlocked = "provision_blocked"

// PendingDisableFailed é o kind da pendência de device que a remoção
// agendada achou ainda ativo no LibreNMS: a desativação falhou ou não
// pegou (R8, nada resolvido em silêncio).
const PendingDisableFailed = "provision_disable_failed"

// PendingIPChanged é o kind da pendência de device cujo IP primário mudou
// depois do provisionamento: o LibreNMS segue no hostname antigo e o
// Netdisco tem o device no IP antigo. O Palantir não troca o hostname nem
// remove o antigo sozinho (R9).
const PendingIPChanged = "provision_ip_changed"

// PendingRemoveFailed é o kind da pendência de remoção que falhou depois da
// carência: o job se adia e tenta de novo a cada removeRetry.
const PendingRemoveFailed = "provision_remove_failed"

// PendingFailed é o kind da pendência de um provisionamento que falhou em
// todas as tentativas (permissão, ferramenta fora): o job segue de hora em
// hora e a pendência fecha quando uma execução dá certo.
const PendingFailed = "provision_failed"

// PendingLibreNMSOrphan é o kind da pendência de device saindo cujo
// librenms_id não existe mais no LibreNMS, mas há lá um device com o IP
// dele: pode ser o mesmo device recadastrado ou outro; o Palantir não o
// desativa sozinho.
const PendingLibreNMSOrphan = "provision_librenms_orphan"

// RemoveRetry é a espera entre tentativas de uma remoção que falhou.
const RemoveRetry = time.Hour

// NetBox é o que o provisionamento lê e grava no NetBox.
type NetBox interface {
	// Device lê o device pelo id; nil, nil quando não existe mais.
	Device(ctx context.Context, id int) (*model.Device, error)
	// SetDeviceIDs grava librenms_id e netdisco_ip (só os preenchidos).
	SetDeviceIDs(ctx context.Context, id int, ids model.ExternalIDs, mode model.Mode) error
	// DevicesWithIP devolve os devices com o IP numa interface.
	DevicesWithIP(ctx context.Context, ip netip.Addr) ([]int, error)
}

// MonitorRegistry é o LibreNMS (desenvolvimento.md, seção 4.3), com a
// leitura da situação atual e a reativação.
type MonitorRegistry interface {
	// Lookup acha o device pelo librenms_id ou, sem ele, pelo IP.
	Lookup(ctx context.Context, id int, ip netip.Addr) (state LibreNMSState, foundID int, err error)
	Ensure(ctx context.Context, d model.Device, snmp config.SNMPCredential, mode model.Mode) (id int, err error)
	Enable(ctx context.Context, id int, mode model.Mode) error
	Disable(ctx context.Context, id int, mode model.Mode) error
	Remove(ctx context.Context, id int, mode model.Mode) error
	// Address é o IP que o LibreNMS consulta para o device (campo ip, ou o
	// hostname se for IP); exists é falso se o device não existe mais lá.
	Address(ctx context.Context, id int) (addr netip.Addr, exists bool, err error)
}

// TopologyRegistry é o Netdisco (seção 4.3). Enlaces manuais ficam só no
// NetBox (decisão de 2026-11-23).
type TopologyRegistry interface {
	Known(ctx context.Context, ip netip.Addr) (bool, error)
	EnsureDiscovered(ctx context.Context, ip netip.Addr, mode model.Mode) error
	Remove(ctx context.Context, ip netip.Addr, mode model.Mode) error
	// RemovePending informa se um delete do device ainda está na fila do
	// Netdisco (queued ou running).
	RemovePending(ctx context.Context, ip netip.Addr) (bool, error)
}

// LogEntry é uma linha de provisioning_log.
type LogEntry struct {
	NetBoxID int
	Target   Target
	Action   ActionKind
	Mode     model.Mode
	Result   string // ok, error, skipped
	Detail   map[string]any
}

// Resultados de provisioning_log.
const (
	ResultOK      = "ok"
	ResultError   = "error"
	ResultSkipped = "skipped"
)

// Recorder grava no banco do Palantir.
type Recorder interface {
	LogAction(ctx context.Context, e LogEntry) error
	OpenPending(ctx context.Context, kind, key string, detail any) error
	ResolvePending(ctx context.Context, kind, key string) error
	SaveIDs(ctx context.Context, name string, ids model.ExternalIDs) error
	// IDsByNetBoxID acha um device excluído pelo vínculo guardado.
	IDsByNetBoxID(ctx context.Context, id int) (name string, ids model.ExternalIDs, ok bool, err error)
	// LastMarker é o último marco de saída do device (MarkDecommission ou
	// MarkRestore) registrado em provisioning_log no modo dado: marcos de
	// dry-run não contam para a carência do apply.
	LastMarker(ctx context.Context, netboxID int, mode model.Mode) (mark ActionKind, at time.Time, ok bool, err error)
	// CountRemovedSinceExit conta os marcos removed desde o último
	// decommission do device (pedidos de remoção no ciclo de saída atual).
	CountRemovedSinceExit(ctx context.Context, netboxID int, mode model.Mode) (int, error)
	// FirstDiscover informa se o discover acabado de registrar é o primeiro
	// com sucesso do device (apply).
	FirstDiscover(ctx context.Context, netboxID int) (bool, error)
	// OtherDevicesWithLibreNMSID lista os outros devices do NetBox ligados
	// ao mesmo device do LibreNMS no id_map.
	OtherDevicesWithLibreNMSID(ctx context.Context, libreID, exceptNetBoxID int) ([]int, error)
}

// Deleted é o último estado de um device excluído, mandado pelo webhook.
type Deleted struct {
	Name       string     `json:"name,omitempty"`
	PrimaryIP  netip.Addr `json:"primary_ip,omitzero"`
	NetdiscoIP netip.Addr `json:"netdisco_ip,omitzero"`
	LibreNMSID int        `json:"librenms_id,omitempty"`
}

// Service aplica a tabela 3.3 a um device.
type Service struct {
	NetBox   NetBox
	Monitor  MonitorRegistry
	Topology TopologyRegistry
	Rec      Recorder
	// Registry diz se um device excluído do NetBox continua no cadastro do
	// Palantir (excluído fora do portal): nil desliga a conferência.
	Registry RegistryGuard
	// Credentials dá a credencial SNMP de cada device do cadastro (ADR
	// 0010, R7); nil bloqueia o cadastro no LibreNMS.
	Credentials CredentialSource
	Mode        model.Mode
	// Grace é a carência entre desativar e remover (R8).
	Grace time.Duration
	Log   *slog.Logger
	// Now é o relógio (trocado nos testes); nil = time.Now.
	Now func() time.Time
	// Inventory guarda o estado de cada device (M4.11); nil desliga.
	Inventory InventoryStore
	// RetryMax é a maior espera entre tentativas (provision.retry_max);
	// zero usa DefaultRetryMax.
	RetryMax time.Duration
	// OnInventory é chamado depois de cada gravação do inventário (aviso
	// na troca de estado); nil desliga.
	OnInventory func(ctx context.Context, inv Inventory, ch InventoryChange)
	// DeviceAuth segura o discover até a community do device estar no
	// device_auth do Netdisco (ADR 0011); nil desliga.
	DeviceAuth DeviceAuthGate
}

// DeviceAuthGate diz se a entrada do device no device_auth do Netdisco já
// vale (gravada e com o backend reiniciado depois).
type DeviceAuthGate interface {
	DeviceAuthReady(ctx context.Context, netboxID int) (bool, error)
}

// waitingDeviceAuth é o motivo do device cujo discover espera o
// device_auth do Netdisco.
const waitingDeviceAuth = "Netdisco: aguardando a community do device no device_auth (netdisco_auth)"

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// pendingKey é a chave da pendência do device: pelo id do NetBox, que não
// muda quando o device é renomeado.
func pendingKey(netboxID int) string { return fmt.Sprintf("netbox-device:%d", netboxID) }

// Outcome diz ao job o que agendar depois.
type Outcome struct {
	// ScheduleRemoval: agendar a remoção após a carência (R8).
	ScheduleRemoval bool
	// Provisioned: algo foi cadastrado ou descoberto de fato (apply); o
	// post_provision_check confere depois.
	Provisioned bool
	// Recheck: a troca de IP segue pendente (apply). A correção é feita à
	// mão nas ferramentas, sem evento do NetBox: o job confere de novo
	// depois de RecheckDelay.
	Recheck bool
}

// RecheckDelay é a espera entre conferências de uma troca de IP pendente.
const RecheckDelay = time.Hour

// target é a identidade do device nas ferramentas.
type target struct {
	name       string
	libreID    int
	ip         netip.Addr
	netdiscoIP netip.Addr
	// oldNetdiscoIP é o IP guardado no id_map quando difere do atual (troca
	// de IP não concluída): na saída, os dois são removidos do Netdisco.
	oldNetdiscoIP netip.Addr
}

func (s *Service) identify(ctx context.Context, netboxID int, d *model.Device, del *Deleted) (target, bool, error) {
	if d != nil {
		t := target{name: d.Name, libreID: d.IDs.LibreNMS, ip: d.MgmtIP, netdiscoIP: d.IDs.NetdiscoIP}
		// O que falta no NetBox (device que perdeu o IP primário ao sair,
		// librenms_id que não foi gravado) vem do id_map.
		_, ids, ok, err := s.Rec.IDsByNetBoxID(ctx, netboxID)
		if err != nil {
			return t, false, err
		}
		if ok {
			t.libreID = cmp.Or(t.libreID, ids.LibreNMS)
			if !t.ip.IsValid() {
				// O IP guardado (o de descoberta) serve para achar o device
				// nas duas ferramentas.
				t.ip = ids.NetdiscoIP
				if !t.netdiscoIP.IsValid() {
					t.netdiscoIP = ids.NetdiscoIP
				}
			}
		}
		if !t.netdiscoIP.IsValid() {
			t.netdiscoIP = t.ip
		}
		if ok && ids.NetdiscoIP.IsValid() && ids.NetdiscoIP != t.netdiscoIP {
			t.oldNetdiscoIP = ids.NetdiscoIP
		}
		return t, true, nil
	}
	var t target
	if del != nil {
		t = target{name: del.Name, libreID: del.LibreNMSID, ip: del.PrimaryIP, netdiscoIP: cmp.Or(del.NetdiscoIP, del.PrimaryIP)}
	}
	name, ids, ok, err := s.Rec.IDsByNetBoxID(ctx, netboxID)
	if err != nil {
		return t, false, err
	}
	if ok {
		t.name = cmpOr(t.name, name)
		if t.libreID == 0 {
			t.libreID = ids.LibreNMS
		}
		switch {
		case !t.netdiscoIP.IsValid():
			t.netdiscoIP = ids.NetdiscoIP
		case ids.NetdiscoIP.IsValid() && ids.NetdiscoIP != t.netdiscoIP:
			// O webhook traz o IP atual e o id_map, o de antes de uma troca
			// não concluída: os dois saem do Netdisco.
			t.oldNetdiscoIP = ids.NetdiscoIP
		}
		if !t.ip.IsValid() {
			// Sem o último estado do webhook: o IP guardado acha o device
			// também no LibreNMS.
			t.ip = ids.NetdiscoIP
		}
	}
	known := t.libreID != 0 || t.ip.IsValid() || t.netdiscoIP.IsValid()
	if t.name == "" {
		t.name = fmt.Sprintf("netbox-id-%d", netboxID)
	}
	return t, known, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// current lê a situação nas ferramentas. Um librenms_id conhecido que não
// existe mais no LibreNMS não cai para a busca pelo IP: o IP pode já ser de
// outro device. Sem librenms_id, o device é procurado pelo IP.
func (s *Service) current(ctx context.Context, t target) (Current, int, error) {
	var cur Current
	foundID := t.libreID
	ip := t.ip
	if t.libreID != 0 {
		ip = netip.Addr{}
	}
	if t.libreID != 0 || ip.IsValid() {
		st, id, err := s.Monitor.Lookup(ctx, t.libreID, ip)
		if err != nil {
			return cur, 0, fmt.Errorf("ler o device no librenms: %w", err)
		}
		cur.LibreNMS, foundID = st, id
	}
	if t.netdiscoIP.IsValid() {
		if r, ok := s.Topology.(TopologyResolver); ok {
			canon, _, err := r.Canonical(ctx, t.netdiscoIP)
			if err != nil {
				return cur, 0, fmt.Errorf("ler o device no netdisco: %w", err)
			}
			cur.NetdiscoKnown, cur.NetdiscoIP = canon.IsValid(), canon
		} else {
			known, err := s.Topology.Known(ctx, t.netdiscoIP)
			if err != nil {
				return cur, 0, fmt.Errorf("ler o device no netdisco: %w", err)
			}
			cur.NetdiscoKnown = known
		}
	}
	return cur, foundID, nil
}

// DeviceSNMP é a credencial SNMP do device com a revisão dela e a revisão
// com que ele está cadastrado no LibreNMS (0: nenhuma registrada).
type DeviceSNMP struct {
	Cred             config.SNMPCredential
	Revision         int64
	LibreNMSRevision int64
}

// RegistryGuard confere o cadastro do Palantir (ADR 0010): Registered é
// verdadeiro quando um cadastro não excluído pelo portal tem o device
// netboxID ou o IP ip. Esse device saiu do NetBox fora do portal: o ciclo o
// recria e nada sai do LibreNMS nem do Netdisco (R8).
//
// Deleting é verdadeiro quando o device do NetBox é de um cadastro excluído
// pelo portal cuja cascata ainda não terminou: ele não é provisionado de
// novo enquanto sai (R4, R8).
type RegistryGuard interface {
	Registered(ctx context.Context, netboxID int, ip netip.Addr) (bool, error)
	Deleting(ctx context.Context, netboxID int) (bool, error)
}

// registered aplica o RegistryGuard ao device excluído.
func (s *Service) registered(ctx context.Context, netboxID int, t target) (bool, error) {
	if s.Registry == nil {
		return false, nil
	}
	ok, err := s.Registry.Registered(ctx, netboxID, t.ip)
	if err != nil {
		return false, fmt.Errorf("conferir o cadastro do device %d: %w", netboxID, err)
	}
	return ok, nil
}

// CredentialSource dá a credencial SNMP do device do cadastro ligado ao
// device do NetBox (nil quando ele não tem) e registra com qual revisão ele
// ficou no LibreNMS (ADR 0010).
type CredentialSource interface {
	SNMP(ctx context.Context, netboxID int) (*DeviceSNMP, error)
	MarkLibreNMS(ctx context.Context, netboxID int, revision int64) error
}

// snmp devolve a credencial do próprio device para o LibreNMS ou o motivo
// de não haver uma utilizável (R7), e a revisão dela.
func (s *Service) snmp(ctx context.Context, netboxID int, d *model.Device) (config.SNMPCredential, string, *DeviceSNMP, error) {
	if d == nil {
		return config.SNMPCredential{}, "sem device", nil, nil
	}
	if s.Credentials == nil {
		return config.SNMPCredential{}, NoDeviceSNMP, nil, nil
	}
	info, err := s.Credentials.SNMP(ctx, netboxID)
	switch {
	case err != nil:
		return config.SNMPCredential{}, "", nil, err
	case info == nil || info.Cred.Community.IsZero():
		return config.SNMPCredential{}, NoDeviceSNMP, nil, nil
	}
	p := config.CredentialProfile{SNMP: &info.Cred}
	// O cadastro no LibreNMS aceita só v1 e v2c (community); v3 vira
	// pendência, não erro repetido do job.
	switch v := strings.ToLower(strings.TrimSpace(p.SNMP.Version)); v {
	case "", "v1", "v2c":
		return *p.SNMP, "", info, nil
	default:
		return config.SNMPCredential{}, fmt.Sprintf("com snmp %s, sem suporte no cadastro (só v1 e v2c)", v), nil, nil
	}
}

// orphanCheck: o librenms_id do device saindo não existe mais, mas o
// LibreNMS pode ter outro device com o IP dele (recadastrado à mão). Sem
// cair para o IP na decisão, o caso vira pendência (R9).
// open informa se a pendência ficou aberta.
func (s *Service) orphanCheck(ctx context.Context, netboxID int, t target) (open bool, err error) {
	_, found, err := s.Monitor.Lookup(ctx, 0, t.ip)
	if err != nil {
		return false, fmt.Errorf("ler o device no librenms: %w", err)
	}
	if found == 0 {
		return false, s.Rec.ResolvePending(ctx, PendingLibreNMSOrphan, pendingKey(netboxID))
	}
	s.Log.WarnContext(ctx, "librenms_id antigo e um device do LibreNMS com o IP do device saindo", "device", t.name, "librenms_id", t.libreID, "encontrado", found)
	return true, s.Rec.OpenPending(ctx, PendingLibreNMSOrphan, pendingKey(netboxID), map[string]any{"device": t.name, "netbox_id": netboxID,
		"librenms_id": t.libreID, "librenms_id_com_o_ip": found, "ip": t.ip.String(),
		"motivo": "o librenms_id do device não existe mais e há outro device do LibreNMS com o IP dele: confira e desative ou remova à mão"})
}

// RecheckIP é a conferência de uma troca de IP pendente, sem evento do
// NetBox: só lê o device e as ferramentas e abre ou fecha a pendência
// PendingIPChanged; não cadastra, não descobre, não desativa e não agenda
// nada. pending diz se a pendência segue aberta em apply (o job confere de
// novo depois de RecheckDelay). Device excluído ou saindo: a remoção cuida
// dele, e a conferência termina.
func (s *Service) RecheckIP(ctx context.Context, netboxID int) (pending bool, err error) {
	d, err := s.NetBox.Device(ctx, netboxID)
	if errors.Is(err, model.ErrUnnamedDevice) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ler o device %d no netbox: %w", netboxID, err)
	}
	if d == nil || d.Status == StatusDecommissioning || s.Mode != model.Apply {
		return false, nil
	}
	t, _, err := s.identify(ctx, netboxID, d, nil)
	if err != nil {
		return false, err
	}
	libreID := t.libreID
	if libreID == 0 && t.ip.IsValid() {
		// Mesma identidade de current: sem librenms_id, pelo IP.
		if _, libreID, err = s.Monitor.Lookup(ctx, 0, t.ip); err != nil {
			return false, fmt.Errorf("ler o device no librenms: %w", err)
		}
	}
	ipc, err := s.ipChanged(ctx, netboxID, d, libreID)
	if err != nil {
		return false, err
	}
	return ipc.pending, nil
}

// Failed registra um provisionamento que falhou em todas as tentativas.
func (s *Service) Failed(ctx context.Context, netboxID int, cause error) error {
	return s.Rec.OpenPending(ctx, PendingFailed, pendingKey(netboxID), map[string]any{"netbox_id": netboxID, "erro": cause.Error(),
		"motivo": "o provisionamento falhou em todas as tentativas; nova tentativa a cada hora"})
}

// ipChange é o resultado de ipChanged.
type ipChange struct {
	// old é o IP antigo que o Netdisco ainda conhece (remoção à mão).
	old netip.Addr
	// moved: o IP do Netdisco não é mais o guardado no id_map.
	moved bool
	// pending: a pendência PendingIPChanged ficou aberta.
	pending bool
}

// ipChanged confere a troca de IP de um device active: o IP do Netdisco
// (netdisco_ip ou o primário) contra o guardado no id_map, e o IP que o
// LibreNMS consulta contra o primário. Abre ou fecha a pendência
// PendingIPChanged; o id_map só passa ao IP novo com a troca concluída.
// Vale para todo device que segue nas ferramentas (active, planned,
// offline...); o que sai (decommissioning, excluído) tem os dois IPs
// removidos na remoção.
func (s *Service) ipChanged(ctx context.Context, netboxID int, d *model.Device, libreID int) (ipChange, error) {
	if d == nil || d.Status == StatusDecommissioning {
		return ipChange{}, nil
	}
	// Netdisco: o IP com que ele conhece o device (netdisco_ip ou, sem ele,
	// o primário) contra o guardado no id_map. Enquanto o Netdisco ainda
	// conhece o IP antigo, a troca fica pendente (remoção à mão).
	cur := cmp.Or(d.IDs.NetdiscoIP, d.MgmtIP)
	if !cur.IsValid() {
		// Sem IP atual não há como conferir a troca: a pendência, se houver,
		// fica como está até o device ganhar um IP (evento do NetBox).
		return ipChange{}, nil
	}
	var ndOld netip.Addr
	ndChanged := false
	_, ids, ok, err := s.Rec.IDsByNetBoxID(ctx, netboxID)
	if err != nil {
		return ipChange{}, err
	}
	if ok && ids.NetdiscoIP.IsValid() && ids.NetdiscoIP != cur {
		ndChanged = true
		oldKnown, err := s.Topology.Known(ctx, ids.NetdiscoIP)
		if err != nil {
			return ipChange{}, fmt.Errorf("ler o device no netdisco: %w", err)
		}
		if oldKnown {
			// O Netdisco ainda tem o device no IP antigo: remover à mão.
			ndOld = ids.NetdiscoIP
		}
	}
	// LibreNMS, por conta própria: o IP que ele consulta deve ser o
	// primário (o hostname é trocado à mão, R9). Vale também para a frota
	// importada, em que o netdisco_ip não muda com o primário.
	var libreAddr netip.Addr
	libreStale := false
	if libreID != 0 && d.MgmtIP.IsValid() {
		addr, exists, err := s.Monitor.Address(ctx, libreID)
		if err != nil {
			return ipChange{}, fmt.Errorf("ler o device no librenms: %w", err)
		}
		switch {
		case !exists:
		case addr.IsValid() && addr != d.MgmtIP:
			libreStale, libreAddr = true, addr
		case !addr.IsValid() && ndChanged:
			// Hostname DNS sem ip: não dá para conferir uma troca em curso.
			libreStale = true
		}
	}
	if !ndOld.IsValid() && !libreStale {
		if s.Mode != model.Apply {
			return ipChange{moved: ndChanged}, nil // em dry-run nada é atualizado: a pendência fica
		}
		if ndChanged {
			// Troca concluída (o IP antigo não está no Netdisco e o LibreNMS
			// consulta o novo): o id_map passa ao IP novo, e a descoberta
			// dele é conferida pelo post_provision_check.
			if err := s.Rec.SaveIDs(ctx, d.Name, model.ExternalIDs{NetBox: netboxID, NetdiscoIP: cur}); err != nil {
				return ipChange{}, err
			}
		}
		return ipChange{moved: ndChanged}, s.Rec.ResolvePending(ctx, PendingIPChanged, pendingKey(netboxID))
	}
	detail := map[string]any{"device": d.Name, "netbox_id": netboxID, "ip_novo": d.MgmtIP.String(),
		"motivo": "o IP do device mudou: troque o hostname no LibreNMS e remova o device antigo do Netdisco à mão"}
	if ndOld.IsValid() {
		detail["netdisco_ip_antigo"] = ndOld.String()
	}
	if libreAddr.IsValid() {
		detail["librenms_ip"] = libreAddr.String()
	}
	s.Log.WarnContext(ctx, "IP do device mudou depois do provisionamento", "device", d.Name, "novo", d.MgmtIP.String(),
		"netdisco_antigo", ndOld.String(), "librenms", libreAddr.String())
	return ipChange{old: ndOld, moved: ndChanged, pending: true}, s.Rec.OpenPending(ctx, PendingIPChanged, pendingKey(netboxID), detail)
}

// claims diz se o vínculo do device saindo já é de outro device do
// NetBox: o device do LibreNMS (pelo id_map) e o IP (numa interface de
// outro device). O que é de outro não é desativado nem removido.
type claims struct{ libre, ip bool }

// claimed confere os vínculos. knownLibreID é o librenms_id que o device
// tinha (custom field, webhook ou id_map); libreID é o achado no LibreNMS.
// Quando os dois diferem, o achado veio pelo IP primário (libreIP) e é do
// dono atual desse IP. ndIP é o IP usado no Netdisco.
func (s *Service) claimed(ctx context.Context, netboxID, knownLibreID, libreID int, libreIP, ndIP netip.Addr) (c claims, err error) {
	if libreID != 0 && libreID != knownLibreID && libreIP.IsValid() {
		taken, err := s.ipTaken(ctx, netboxID, libreIP)
		if err != nil {
			return c, err
		}
		c.libre = taken
	}
	if libreID != 0 {
		others, err := s.Rec.OtherDevicesWithLibreNMSID(ctx, libreID, netboxID)
		if err != nil {
			return c, err
		}
		for _, o := range others {
			d, err := s.NetBox.Device(ctx, o)
			if errors.Is(err, model.ErrUnnamedDevice) {
				c.libre = true // existe, só não tem nome
				break
			}
			if err != nil {
				return c, fmt.Errorf("ler o device %d no netbox: %w", o, err)
			}
			if d != nil {
				c.libre = true
				break
			}
		}
	}
	if ndIP.IsValid() {
		if c.ip, err = s.ipTaken(ctx, netboxID, ndIP); err != nil {
			return c, err
		}
	}
	return c, nil
}

// ipTaken informa se o IP está numa interface de outro device do NetBox.
// IP também em FHRP ou VM não conta: um IP virtual compartilhado não muda o
// dono do device.
func (s *Service) ipTaken(ctx context.Context, netboxID int, ip netip.Addr) (bool, error) {
	ids, err := s.NetBox.DevicesWithIP(ctx, ip)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(ids, func(id int) bool { return id > 0 && id != netboxID }), nil
}

// keep filtra as ações sobre vínculos que já são de outro device e
// registra as que ficaram de fora.
func (s *Service) keep(ctx context.Context, netboxID int, name string, acts []Action, c claims) ([]Action, error) {
	var out []Action
	for _, a := range acts {
		if (a.Target == LibreNMS && c.libre) || (a.Target == Netdisco && c.ip) {
			s.Log.WarnContext(ctx, "vínculo agora é de outro device do netbox: ação ignorada", "device", name, "target", a.Target, "action", a.Kind)
			e := LogEntry{NetBoxID: netboxID, Target: a.Target, Action: a.Kind, Mode: s.Mode, Result: ResultSkipped,
				Detail: map[string]any{"device": name, "motivo": "vínculo agora é de outro device do NetBox"}}
			if err := s.Rec.LogAction(ctx, e); err != nil {
				return nil, fmt.Errorf("gravar provisioning_log: %w", err)
			}
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// mark registra um marco de saída do device.
func (s *Service) mark(ctx context.Context, netboxID int, name string, m ActionKind) error {
	e := LogEntry{NetBoxID: netboxID, Target: TargetNetBox, Action: m, Mode: s.Mode, Result: ResultOK, Detail: map[string]any{"device": name}}
	if err := s.Rec.LogAction(ctx, e); err != nil {
		return fmt.Errorf("gravar provisioning_log: %w", err)
	}
	return nil
}

// Provision aplica a tabela 3.3 ao device netboxID. del vem do webhook de
// exclusão. Erro numa ferramenta não impede a outra; o erro devolvido faz o
// job tentar de novo, e a repetição é idempotente (R3): a situação atual é
// lida de novo antes de decidir.
func (s *Service) Provision(ctx context.Context, netboxID int, del *Deleted) (Outcome, error) {
	if del != nil {
		// O último estado só vem neste evento: vai para o id_map antes de
		// qualquer leitura que possa falhar. Só o que o próprio device
		// tinha; o achado nas ferramentas é conferido depois.
		// O librenms_id do webhook só entra depois da conferência de dono
		// (pode ser de outro device); a remoção agendada leva o webhook.
		ids := model.ExternalIDs{NetBox: netboxID, NetdiscoIP: cmp.Or(del.NetdiscoIP, del.PrimaryIP)}
		_, known, ok, err := s.Rec.IDsByNetBoxID(ctx, netboxID)
		if err != nil {
			return Outcome{}, err
		}
		if ok && known.NetdiscoIP.IsValid() {
			// O IP já guardado (de antes de uma troca não concluída) fica:
			// a remoção tira os dois.
			ids.NetdiscoIP = netip.Addr{}
		}
		if err := s.Rec.SaveIDs(ctx, cmpOr(del.Name, fmt.Sprintf("netbox-id-%d", netboxID)), ids); err != nil {
			return Outcome{}, err
		}
	}
	d, err := s.NetBox.Device(ctx, netboxID)
	if errors.Is(err, model.ErrUnnamedDevice) {
		s.Log.InfoContext(ctx, "device sem nome no netbox: não é provisionado", "netbox_id", netboxID)
		// O job termina aqui: as pendências do provisionamento não valem
		// mais e nada mais as fecharia.
		for _, k := range []string{PendingBlocked, PendingFailed, PendingIPChanged} {
			if err := s.Rec.ResolvePending(ctx, k, pendingKey(netboxID)); err != nil {
				return Outcome{}, err
			}
		}
		return Outcome{}, nil
	}
	if err != nil {
		return Outcome{}, fmt.Errorf("ler o device %d no netbox: %w", netboxID, err)
	}
	t, known, err := s.identify(ctx, netboxID, d, del)
	if err != nil {
		return Outcome{}, err
	}
	if d == nil {
		// Device excluído: a pendência de pré-requisitos não vale mais (a de
		// troca de IP fecha quando a remoção tira os dois IPs).
		for _, k := range []string{PendingBlocked} {
			if err := s.Rec.ResolvePending(ctx, k, pendingKey(netboxID)); err != nil {
				return Outcome{}, err
			}
		}
	}
	if d == nil {
		reg, err := s.registered(ctx, netboxID, t)
		if err != nil {
			return Outcome{}, err
		}
		if reg {
			// Excluído do NetBox fora do portal: o device continua no
			// cadastro, o ciclo o recria e ele fica nas ferramentas (R8).
			s.Log.WarnContext(ctx, "device excluído do netbox fora do portal: continua no cadastro e será recriado; nada sai das ferramentas",
				"netbox_id", netboxID, "device", t.name)
			e := LogEntry{NetBoxID: netboxID, Target: TargetNetBox, Action: MarkRegistryKeep, Mode: s.Mode, Result: ResultSkipped,
				Detail: map[string]any{"device": t.name, "motivo": "excluído fora do portal; o cadastro o recria (R8)"}}
			if err := s.Rec.LogAction(ctx, e); err != nil {
				return Outcome{}, fmt.Errorf("gravar provisioning_log: %w", err)
			}
			return Outcome{}, nil
		}
	}
	if d != nil && s.Registry != nil {
		deleting, err := s.Registry.Deleting(ctx, netboxID)
		if err != nil {
			return Outcome{}, fmt.Errorf("conferir o cadastro do device %d: %w", netboxID, err)
		}
		if deleting {
			// Excluído pelo portal, ainda no NetBox: a cascata (Purge) o
			// tira das ferramentas; nada é cadastrado de novo.
			s.Log.InfoContext(ctx, "device excluído pelo portal, ainda saindo: não é provisionado", "netbox_id", netboxID, "device", t.name)
			return Outcome{}, nil
		}
	}
	if d == nil && !known {
		s.Log.InfoContext(ctx, "device excluído sem vínculo conhecido: nada a desprovisionar", "netbox_id", netboxID)
		s.saveInventory(ctx, inventoryOf(netboxID, t.name, nil, LibreNMSAbsent, 0, false, StateDeleted, nil, s.Mode))
		if s.Mode == model.Apply {
			return Outcome{}, s.resolveExit(ctx, netboxID)
		}
		return Outcome{}, nil
	}

	cur, libreID, err := s.current(ctx, t)
	if err != nil {
		return Outcome{}, err
	}
	if (d == nil || d.Status == StatusDecommissioning) && !cur.NetdiscoKnown && t.oldNetdiscoIP.IsValid() {
		if cur.NetdiscoKnown, err = s.Topology.Known(ctx, t.oldNetdiscoIP); err != nil {
			return Outcome{}, fmt.Errorf("ler o device no netdisco: %w", err)
		}
	}
	ipc, err := s.ipChanged(ctx, netboxID, d, cmp.Or(t.libreID, libreID))
	if err != nil {
		return Outcome{}, err
	}
	// Device saindo, ou device do LibreNMS achado pelo IP: o device do
	// LibreNMS e o IP podem ser de outro device do NetBox (recriado, IP
	// compartilhado numa migração). O que for de outro não é desativado,
	// removido, reativado nem ligado a este device.
	leaving := d == nil || d.Status == StatusDecommissioning
	var c claims
	if leaving || (libreID != 0 && libreID != t.libreID) {
		if c, err = s.claimed(ctx, netboxID, t.libreID, libreID, t.ip, t.netdiscoIP); err != nil {
			return Outcome{}, err
		}
	}
	if d == nil {
		// O último estado do device excluído só vem neste evento: fica no
		// id_map para a remoção após a carência (banco do Palantir, não
		// gravação externa).
		ids := model.ExternalIDs{NetBox: netboxID}
		if !c.libre {
			ids.LibreNMS = libreID
		}
		if !c.ip && !t.oldNetdiscoIP.IsValid() {
			// Com um IP antigo guardado (troca não concluída), ele fica: a
			// remoção usa o do webhook e o guardado.
			ids.NetdiscoIP = t.netdiscoIP
		}
		if err := s.Rec.SaveIDs(ctx, t.name, ids); err != nil {
			return Outcome{}, err
		}
	}
	snmp, snmpProblem, snmpInfo, err := s.snmp(ctx, netboxID, d)
	if err != nil {
		return Outcome{}, err
	}
	// Credencial trocada depois do cadastro no LibreNMS: recadastra. Sem
	// revisão registrada (device que já estava lá), nada muda; a revisão
	// atual vira a referência abaixo.
	snmpChanged := snmpInfo != nil && snmpInfo.LibreNMSRevision != 0 && snmpInfo.LibreNMSRevision != snmpInfo.Revision
	dec := Decide(Input{Device: d, Current: cur, HasSNMP: snmpProblem == "", SNMPProblem: snmpProblem, SNMPChanged: snmpChanged})
	if leaving && t.libreID != 0 && cur.LibreNMS == LibreNMSAbsent && t.ip.IsValid() {
		orphan, err := s.orphanCheck(ctx, netboxID, t)
		if err != nil {
			return Outcome{}, err
		}
		if orphan {
			// Sem nada a remover, nenhum outro job voltaria ao device: a
			// remoção agendada fecha a pendência quando termina.
			dec.ScheduleRemoval = true
		}
	}
	if d == nil && !dec.ScheduleRemoval && s.Mode == model.Apply {
		// Excluído e em nenhuma ferramenta: as pendências dele fecham.
		if err := s.resolveExit(ctx, netboxID); err != nil {
			return Outcome{}, err
		}
	}
	switch {
	case leaving && len(dec.Actions) > 0:
		if dec.Actions, err = s.keep(ctx, netboxID, t.name, dec.Actions, c); err != nil {
			return Outcome{}, err
		}
	case !leaving && c.libre:
		dec.Actions = slices.DeleteFunc(dec.Actions, func(a Action) bool { return a.Target == LibreNMS })
		cur.LibreNMS = LibreNMSAbsent // o achado é de outro device (inventário)
		dec.Blocked = append(dec.Blocked, fmt.Sprintf("librenms: o device com o IP %s já é de outro device do NetBox", t.ip))
	}
	// Conferência de verdade do Netdisco (M4.11): o discover é um job da
	// fila dele, que falha em silêncio.
	var ndJob, ndWait string
	var ndBlocked []string
	if s.DeviceAuth != nil && slices.Contains(dec.Actions, Action{Netdisco, ActionDiscover}) {
		// Sem a community no device_auth, o discover falharia por SNMP
		// (ADR 0011): espera o netdisco_auth, e o provision_retry volta.
		ready, err := s.DeviceAuth.DeviceAuthReady(ctx, netboxID)
		if err != nil {
			return Outcome{}, fmt.Errorf("conferir o device_auth do netdisco: %w", err)
		}
		if !ready {
			dec.Actions = slices.DeleteFunc(dec.Actions, func(a Action) bool { return a == Action{Netdisco, ActionDiscover} })
			ndWait = waitingDeviceAuth
		}
	}
	// Esperando o device_auth, nada é pedido nesta tentativa: a sequência
	// de discover recomeça quando a entrada valer.
	switch {
	case ndWait != "":
	case d != nil && d.Status == StatusActive && len(Prerequisites(*d)) == 0 && !cur.NetdiscoKnown:
		ndJob, ndBlocked, err = s.watchDiscover(ctx, netboxID, t, &dec)
		if err != nil {
			return Outcome{}, err
		}
	default:
		if err := s.Rec.ResolvePending(ctx, PendingNetdiscoNotDiscovered, pendingKey(netboxID)); err != nil {
			return Outcome{}, err
		}
	}
	// Verificação severa (ADR 0010): o device que o Netdisco conhece é
	// mesmo este e tem portas.
	var ndLearn netip.Addr
	if d != nil && d.Status == StatusActive && len(Prerequisites(*d)) == 0 && cur.NetdiscoKnown {
		var vb []string
		var conflict bool
		if vb, ndLearn, conflict, err = s.verifyNetdisco(ctx, netboxID, t, cur); err != nil {
			return Outcome{}, err
		}
		ndBlocked = append(ndBlocked, vb...)
		if conflict {
			cur.NetdiscoKnown = false // o device conhecido é outro: este não está no Netdisco
		}
		if ndLearn.IsValid() {
			t.netdiscoIP = ndLearn
		}
	}

	// Marcos de saída: a carência conta do primeiro evento de saída, e
	// recomeça se o device voltou e saiu de novo (R8).
	mark, _, hasMark, err := s.Rec.LastMarker(ctx, netboxID, s.Mode)
	if err != nil {
		return Outcome{}, err
	}
	switch {
	case dec.ScheduleRemoval && (!hasMark || (mark != MarkDecommission && mark != MarkRemoved)):
		if err := s.mark(ctx, netboxID, t.name, MarkDecommission); err != nil {
			return Outcome{}, err
		}
	case !leaving && hasMark && (mark == MarkDecommission || mark == MarkRemoved):
		// Voltou (também depois de uma remoção completa): a próxima saída
		// conta a carência inteira de novo.
		if err := s.mark(ctx, netboxID, t.name, MarkRestore); err != nil {
			return Outcome{}, err
		}
	}
	if !leaving {
		// Voltou: as pendências da saída não valem mais (a de troca de IP
		// segue com ipChanged).
		for _, k := range []string{PendingDisableFailed, PendingRemoveFailed, PendingLibreNMSOrphan} {
			if err := s.Rec.ResolvePending(ctx, k, pendingKey(netboxID)); err != nil {
				return Outcome{}, err
			}
		}
	}

	if snmpInfo != nil && snmpInfo.LibreNMSRevision == 0 && cur.LibreNMS == LibreNMSActive && s.Mode == model.Apply &&
		!slices.Contains(dec.Actions, Action{LibreNMS, ActionReAdd}) {
		// Já estava no LibreNMS antes do registro da revisão: a atual é a
		// referência, sem recadastrar.
		if err := s.Credentials.MarkLibreNMS(ctx, netboxID, snmpInfo.Revision); err != nil {
			return Outcome{}, err
		}
	}
	out := Outcome{ScheduleRemoval: dec.ScheduleRemoval, Recheck: ipc.pending && s.Mode == model.Apply}
	learned := model.ExternalIDs{}
	if d != nil && libreID != 0 && libreID != d.IDs.LibreNMS && !c.libre {
		learned.LibreNMS = libreID // já estava no LibreNMS sem o vínculo no NetBox
	}
	var errs []error
	// A situação depois das ações, para o inventário: o cadastro e a
	// reativação valem na hora; a descoberta do Netdisco é assíncrona.
	libreAfter := cur.LibreNMS
	var failures []string
	for _, a := range dec.Actions {
		detail := map[string]any{"device": t.name}
		var err error
		switch a {
		case Action{LibreNMS, ActionEnsure}, Action{LibreNMS, ActionReAdd}:
			if a.Kind == ActionReAdd {
				// Troca da credencial SNMP: a API não muda a community de
				// um device existente, então ele sai e volta com a nova.
				detail["librenms_id_anterior"] = libreID
				if err = s.Monitor.Remove(ctx, libreID, s.Mode); err != nil {
					break
				}
				if s.Mode == model.Apply {
					libreAfter = LibreNMSAbsent
				}
			}
			var id int
			id, err = s.Monitor.Ensure(ctx, *d, snmp, s.Mode)
			if err == nil && id > 0 {
				learned.LibreNMS = id
				detail["librenms_id"] = id
			}
			if err == nil && s.Mode == model.Apply && snmpInfo != nil {
				if merr := s.Credentials.MarkLibreNMS(ctx, netboxID, snmpInfo.Revision); merr != nil {
					errs = append(errs, merr)
				}
			}
			if errors.Is(err, librenms.ErrRejected) {
				// Recusa do LibreNMS (SNMP sem resposta, duplicado): vira
				// pendência e não é repetida, para não sondar o device de
				// novo a cada tentativa; o próximo evento tenta outra vez.
				dec.Blocked = append(dec.Blocked, err.Error())
				if lerr := s.logOnly(ctx, netboxID, a, detail, err); lerr != nil {
					errs = append(errs, lerr)
				}
				continue
			}
		case Action{LibreNMS, ActionEnable}:
			err = s.Monitor.Enable(ctx, libreID, s.Mode)
		case Action{LibreNMS, ActionDisable}:
			err = s.Monitor.Disable(ctx, libreID, s.Mode)
		case Action{Netdisco, ActionDiscover}:
			// O IP do Netdisco: netdisco_ip, se houver; senão o primário.
			// O netdisco_ip não é gravado a partir da descoberta: sem ele,
			// a identidade acompanha a troca de IP primário.
			err = s.Topology.EnsureDiscovered(ctx, t.netdiscoIP, s.Mode)
		default:
			err = fmt.Errorf("ação %s/%s fora da tabela 3.3", a.Target, a.Kind)
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", a.Target, err))
		} else if s.Mode == model.Apply {
			switch a.Kind {
			case ActionEnsure, ActionEnable, ActionReAdd:
				libreAfter = LibreNMSActive
			case ActionDisable:
				libreAfter = LibreNMSDisabled
			}
		}
		if err := s.record(ctx, netboxID, a, detail, err); err != nil {
			errs = append(errs, err)
		}
		// A conferência é do primeiro cadastro: um device novo no LibreNMS
		// ou a descoberta pedida a um Netdisco que não o conhecia. Repetir o
		// discover (Netdisco ainda sem o device) ou reativar não anuncia de
		// novo.
		if err == nil && s.Mode == model.Apply {
			switch a {
			case Action{LibreNMS, ActionEnsure}, Action{LibreNMS, ActionReAdd}:
				out.Provisioned = true
			case Action{Netdisco, ActionDiscover}:
				first, ferr := s.Rec.FirstDiscover(ctx, netboxID)
				if ferr != nil {
					errs = append(errs, ferr)
				}
				// A descoberta do IP novo depois de uma troca também é
				// conferida (nenhum outro evento a confirmaria).
				out.Provisioned = out.Provisioned || first || ipc.moved
			}
		}
	}

	if d != nil {
		if len(dec.Blocked) > 0 {
			if err := s.Rec.OpenPending(ctx, PendingBlocked, pendingKey(netboxID), map[string]any{"device": t.name, "netbox_id": netboxID, "motivos": dec.Blocked}); err != nil {
				errs = append(errs, err)
			}
			s.Log.WarnContext(ctx, "device não provisionado (R7)", "device", t.name, "motivos", strings.Join(dec.Blocked, "; "))
		} else if err := s.Rec.ResolvePending(ctx, PendingBlocked, pendingKey(netboxID)); err != nil {
			errs = append(errs, err)
		}
	}

	if ndLearn.IsValid() && ndLearn != d.IDs.NetdiscoIP {
		learned.NetdiscoIP = ndLearn // o IP canônico do Netdisco (alias, ADR 0010)
	}
	if d != nil && (learned.LibreNMS != 0 || learned.NetdiscoIP.IsValid()) {
		if err := s.NetBox.SetDeviceIDs(ctx, netboxID, learned, s.Mode); err != nil {
			errs = append(errs, fmt.Errorf("gravar os vínculos no netbox: %w", err))
		}
	}
	if d != nil && s.Mode == model.Apply && (learned.LibreNMS != 0 || out.Provisioned || cur.NetdiscoKnown || libreID != 0) {
		// Também para o device que já estava nas ferramentas (frota
		// importada): o IP do Netdisco no id_map serve à troca de IP e à
		// remoção. Repetir não muda nada (R3).
		// id_map com o IP do Netdisco, para desprovisionar depois da exclusão.
		libre := learned.LibreNMS
		if !c.libre {
			libre = cmp.Or(libre, libreID)
		}
		ids := model.ExternalIDs{NetBox: netboxID, LibreNMS: libre, NetdiscoIP: t.netdiscoIP}
		if ipc.old.IsValid() || t.oldNetdiscoIP.IsValid() {
			// O IP antigo de uma troca não concluída fica no id_map (também
			// com o device saindo): a remoção tira os dois.
			ids.NetdiscoIP = netip.Addr{}
		}
		if err := s.Rec.SaveIDs(ctx, t.name, ids); err != nil {
			errs = append(errs, err)
		}
	}
	state, reasons, retry := classify(d, libreAfter, cur.NetdiscoKnown, append(slices.Clone(dec.Blocked), ndBlocked...), failures, s.Mode)
	if ndWait != "" && (state == StateWaiting || state == StateDryRun) {
		reasons = append(reasons, ndWait)
	}
	if len(failures) == 0 && len(errs) > 0 && state != StateDeleted && state != StateLeaving {
		// Falha do banco ou do NetBox, não das ferramentas.
		state = StateFailed
		for _, e := range errs {
			reasons = append(reasons, e.Error())
		}
	}
	inv := inventoryOf(netboxID, t.name, d, libreAfter, cmp.Or(learned.LibreNMS, libreID), cur.NetdiscoKnown, state, reasons, s.Mode)
	inv.Retry, inv.NetdiscoJob = retry || state == StateFailed, ndJob
	s.saveInventory(ctx, inv)
	if len(errs) == 0 {
		// Em qualquer modo: a pendência de falha também abre em dry-run.
		if err := s.Rec.ResolvePending(ctx, PendingFailed, pendingKey(netboxID)); err != nil {
			errs = append(errs, err)
		}
	}
	return out, errors.Join(errs...)
}

// maxRedeletes limita os pedidos de remoção num ciclo de saída.
const maxRedeletes = 3

// VerifyDelay é a espera entre pedir a remoção ao Netdisco (um job da
// fila dele, que falha em silêncio) e conferir que o device saiu.
const VerifyDelay = 30 * time.Minute

// Remove executa a remoção agendada (R8): só remove se o device continua
// em decommissioning ou foi excluído do NetBox e se a saída já tem a
// carência inteira; senão devolve quanto falta (wait > 0), para o job
// esperar de novo. A carência conta do marco de saída ou, sem ele, de since
// (quando a remoção foi agendada). Um device que voltou e saiu de novo conta
// a carência da nova saída. Se o device ainda está ativo no LibreNMS (a
// desativação falhou), desativa agora e espera a carência inteira. Depois de
// pedir a remoção ao Netdisco, volta em VerifyDelay para conferir.
func (s *Service) Remove(ctx context.Context, netboxID int, del *Deleted, since time.Time) (wait time.Duration, err error) {
	defer func() {
		if err != nil {
			// A falha aparece como pendência; o job se adia. Contexto novo:
			// o do job pode ter estourado o prazo.
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			perr := s.Rec.OpenPending(pctx, PendingRemoveFailed, pendingKey(netboxID), map[string]any{"netbox_id": netboxID, "erro": err.Error(),
				"motivo": "a remoção agendada falhou; nova tentativa a cada hora"})
			if perr != nil {
				s.Log.ErrorContext(ctx, "pendência da remoção não gravada", "netbox_id", netboxID, "erro", perr.Error())
			}
		}
	}()
	d, err := s.NetBox.Device(ctx, netboxID)
	if errors.Is(err, model.ErrUnnamedDevice) {
		// Perdeu o nome durante a carência: não some em silêncio (R9).
		return 0, s.Rec.OpenPending(ctx, PendingRemoveFailed, pendingKey(netboxID), map[string]any{"netbox_id": netboxID,
			"motivo": "o device ficou sem nome no NetBox: a remoção agendada não é feita; dê um nome ou remova à mão do LibreNMS e do Netdisco"})
	}
	if err != nil {
		return 0, fmt.Errorf("ler o device %d no netbox: %w", netboxID, err)
	}
	t, known, err := s.identify(ctx, netboxID, d, del)
	if err != nil {
		return 0, err
	}
	if d == nil {
		reg, err := s.registered(ctx, netboxID, t)
		if err != nil {
			return 0, err
		}
		if reg {
			s.Log.InfoContext(ctx, "remoção cancelada: o device continua no cadastro do palantir (excluído fora do portal)", "netbox_id", netboxID, "device", t.name)
			return 0, s.Rec.ResolvePending(ctx, PendingRemoveFailed, pendingKey(netboxID))
		}
	}
	if d == nil && !known {
		// Nada a remover que se saiba: não some em silêncio (R9).
		s.Log.WarnContext(ctx, "remoção sem vínculo conhecido do device excluído", "netbox_id", netboxID)
		return 0, s.Rec.OpenPending(ctx, PendingRemoveFailed, pendingKey(netboxID), map[string]any{"netbox_id": netboxID,
			"motivo": "device excluído sem vínculo conhecido (librenms_id, IP): confira à mão no LibreNMS e no Netdisco"})
	}
	cur, libreID, err := s.current(ctx, t)
	if err != nil {
		return 0, err
	}
	ndIPs, err := s.netdiscoTargets(ctx, netboxID, t)
	if err != nil {
		return 0, err
	}
	cur.NetdiscoKnown = len(ndIPs) > 0
	acts := DecideRemoval(Input{Device: d, Current: cur})
	if len(acts) > 0 {
		c, err := s.claimed(ctx, netboxID, t.libreID, libreID, t.ip, netip.Addr{})
		if err != nil {
			return 0, err
		}
		if c.libre {
			cur.LibreNMS = LibreNMSAbsent // de outro device: nem desativa nem remove
		}
		if acts, err = s.keep(ctx, netboxID, t.name, acts, c); err != nil {
			return 0, err
		}
	}
	if len(acts) == 0 {
		if d != nil && d.Status != StatusDecommissioning {
			s.Log.InfoContext(ctx, "remoção cancelada: o device não está mais em decommissioning", "device", t.name, "status", d.Status)
			// Voltou: a troca de IP, se houver, segue com ipChanged.
			for _, k := range []string{PendingDisableFailed, PendingRemoveFailed, PendingLibreNMSOrphan} {
				if err := s.Rec.ResolvePending(ctx, k, pendingKey(netboxID)); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}
		// Não está mais em nenhuma ferramenta: o ciclo de saída fecha (um
		// device redescoberto depois conta a carência inteira de novo).
		if err := s.mark(ctx, netboxID, t.name, MarkRestore); err != nil {
			return 0, err
		}
		if s.Mode != model.Apply {
			return 0, nil // em dry-run nada saiu de fato: as pendências ficam
		}
		return 0, s.resolveExit(ctx, netboxID)
	}
	if cur.LibreNMS == LibreNMSActive && s.Mode == model.Apply {
		// Em dry-run a desativação na saída foi simulada: o LibreNMS segue
		// ativo e a remoção simulada segue o marco.
		if err := s.Rec.OpenPending(ctx, PendingDisableFailed, pendingKey(netboxID), map[string]any{"device": t.name, "netbox_id": netboxID, "librenms_id": libreID,
			"motivo": "a remoção agendada achou o device ainda ativo no LibreNMS; desativado de novo e a carência recomeça"}); err != nil {
			return 0, err
		}
		derr := s.Monitor.Disable(ctx, libreID, s.Mode)
		if err := s.record(ctx, netboxID, Action{LibreNMS, ActionDisable}, map[string]any{"device": t.name}, derr); err != nil && derr == nil {
			return 0, err
		}
		if derr != nil {
			// Não desativou: tenta de novo em 1 h, sem esperar a carência
			// inteira com o device ainda monitorado.
			return RemoveRetry, nil
		}
		// Desativado: a carência recomeça e o job espera; a pendência fica
		// aberta até o device ser removido.
		if err := s.mark(ctx, netboxID, t.name, MarkDecommission); err != nil {
			return 0, err
		}
		s.Log.WarnContext(ctx, "remoção adiada: o device ainda estava ativo no LibreNMS; desativado agora (R8)", "device", t.name)
		return s.Grace, nil
	}
	mark, at, ok, err := s.Rec.LastMarker(ctx, netboxID, s.Mode)
	if err != nil {
		return 0, err
	}
	switch {
	case ok && mark == MarkRemoved:
		// Conferência: a remoção já foi pedida e o device ainda está numa
		// ferramenta. Com o delete ainda na fila do Netdisco, só espera.
		for _, ip := range ndIPs {
			pending, err := s.Topology.RemovePending(ctx, ip)
			if err != nil {
				return 0, err
			}
			if pending {
				s.Log.InfoContext(ctx, "delete ainda na fila do netdisco; confere de novo depois", "device", t.name, "ip", ip.String())
				return VerifyDelay, nil
			}
		}
		// O delete rodou (ou falhou em silêncio) e o device segue lá. Um
		// device ainda cabeado volta pela descoberta dos vizinhos: depois de
		// maxRedeletes pedidos no ciclo, só a pendência fica, sem laço.
		asked, err := s.Rec.CountRemovedSinceExit(ctx, netboxID, s.Mode)
		if err != nil {
			return 0, err
		}
		if asked >= maxRedeletes {
			if err := s.Rec.OpenPending(ctx, PendingRemoveFailed, pendingKey(netboxID), map[string]any{"device": t.name, "netbox_id": netboxID,
				"motivo": "o device volta ao Netdisco depois de cada remoção (ainda cabeado? descoberta pelos vizinhos): remova à mão ou desligue a descoberta dele"}); err != nil {
				return 0, err
			}
			s.Log.WarnContext(ctx, "device volta ao netdisco depois de cada remoção; o palantir para de pedir", "device", t.name)
			// Sem pedir de novo, segue conferindo: quando o device sair, a
			// pendência fecha.
			return RemoveRetry, nil
		}
		if err := s.Rec.OpenPending(ctx, PendingRemoveFailed, pendingKey(netboxID), map[string]any{"device": t.name, "netbox_id": netboxID,
			"motivo": "a remoção foi pedida e o device ainda está no Netdisco ou no LibreNMS; pedida de novo"}); err != nil {
			return 0, err
		}
	case ok && mark == MarkDecommission:
		if left := at.Add(s.Grace).Sub(s.now()); left > 0 {
			s.Log.InfoContext(ctx, "remoção adiada: a carência conta da saída atual (R8)", "device", t.name, "faltam", left.String())
			return left, nil
		}
	default:
		// Sem marco da saída atual (a exclusão falhou antes de gravá-lo): a
		// carência conta de quando a remoção foi agendada ou, se o device
		// voltou depois disso, da volta (o job pode ser de uma saída antiga).
		start := since
		if start.IsZero() {
			start = s.now()
		}
		if ok && mark == MarkRestore && at.After(start) {
			start = at
		}
		if left := start.Add(s.Grace).Sub(s.now()); left > 0 {
			return left, nil
		}
	}
	var errs []error
	askedNetdisco := false
	for _, a := range acts {
		if a.Target == LibreNMS {
			err := s.Monitor.Remove(ctx, libreID, s.Mode)
			if err := s.record(ctx, netboxID, a, map[string]any{"device": t.name}, err); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		for _, ip := range ndIPs {
			err := s.Topology.Remove(ctx, ip, s.Mode)
			if err := s.record(ctx, netboxID, a, map[string]any{"device": t.name, "ip": ip.String()}, err); err != nil {
				errs = append(errs, err)
			}
			askedNetdisco = true
		}
	}
	if len(errs) > 0 {
		// A remoção não pode se perder por esgotar as tentativas do job: vira
		// pendência e o job se adia (R8, R9).
		detail := map[string]any{"device": t.name, "netbox_id": netboxID, "erro": errors.Join(errs...).Error(),
			"motivo": "a remoção depois da carência falhou; nova tentativa a cada hora"}
		if err := s.Rec.OpenPending(ctx, PendingRemoveFailed, pendingKey(netboxID), detail); err != nil {
			return 0, errors.Join(append(errs, err)...)
		}
		s.Log.WarnContext(ctx, "remoção falhou; nova tentativa em 1 h", "device", t.name, "erro", errors.Join(errs...).Error())
		return RemoveRetry, nil
	}
	if s.Mode != model.Apply {
		// Remoção simulada: nada saiu de fato, as pendências ficam.
		return 0, s.mark(ctx, netboxID, t.name, MarkRestore)
	}
	if askedNetdisco {
		// O Netdisco só põe o delete na fila: confere daqui a pouco.
		if err := s.mark(ctx, netboxID, t.name, MarkRemoved); err != nil {
			return 0, err
		}
		return VerifyDelay, nil
	}
	if err := s.mark(ctx, netboxID, t.name, MarkRestore); err != nil {
		return 0, err
	}
	return 0, s.resolveExit(ctx, netboxID)
}

// Purge tira o device do LibreNMS e do Netdisco na hora, sem carência: é a
// cascata da exclusão pelo portal (R4, R8, ADR 0010). del traz o último
// estado do device no NetBox (lido antes de apagá-lo de lá). O que já é de
// outro device do NetBox fica. Falha numa ferramenta não impede a outra;
// o erro volta e vira pendência, e a cascata é tentada de novo no ciclo.
// Em dry-run nada é enviado (R2).
func (s *Service) Purge(ctx context.Context, netboxID int, del *Deleted) error {
	d, err := s.NetBox.Device(ctx, netboxID)
	if errors.Is(err, model.ErrUnnamedDevice) {
		d, err = nil, nil
	}
	if err != nil {
		return fmt.Errorf("ler o device %d no netbox: %w", netboxID, err)
	}
	t, known, err := s.identify(ctx, netboxID, d, del)
	if err != nil {
		return err
	}
	if !known {
		s.Log.InfoContext(ctx, "exclusão pelo portal: device sem vínculo nas ferramentas", "netbox_id", netboxID, "device", t.name)
		if s.Mode == model.Apply {
			return s.resolveExit(ctx, netboxID)
		}
		return nil
	}
	cur, libreID, err := s.current(ctx, t)
	if err != nil {
		return err
	}
	ndIPs, err := s.netdiscoTargets(ctx, netboxID, t)
	if err != nil {
		return err
	}
	cur.NetdiscoKnown = len(ndIPs) > 0
	acts := DecideRemoval(Input{Current: cur})
	if len(acts) > 0 {
		c, err := s.claimed(ctx, netboxID, t.libreID, libreID, t.ip, netip.Addr{})
		if err != nil {
			return err
		}
		if acts, err = s.keep(ctx, netboxID, t.name, acts, c); err != nil {
			return err
		}
	}
	var errs []error
	for _, a := range acts {
		if a.Target == LibreNMS {
			rerr := s.Monitor.Remove(ctx, libreID, s.Mode)
			if err := s.record(ctx, netboxID, a, map[string]any{"device": t.name, "motivo": "excluído pelo portal"}, rerr); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		for _, ip := range ndIPs {
			rerr := s.Topology.Remove(ctx, ip, s.Mode)
			if err := s.record(ctx, netboxID, a, map[string]any{"device": t.name, "ip": ip.String(), "motivo": "excluído pelo portal"}, rerr); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(errs) > 0 {
		err := errors.Join(errs...)
		if perr := s.Rec.OpenPending(ctx, PendingRemoveFailed, pendingKey(netboxID), map[string]any{"device": t.name, "netbox_id": netboxID,
			"erro": err.Error(), "motivo": "a exclusão pelo portal não tirou o device de todas as ferramentas; o ciclo tenta de novo"}); perr != nil {
			return errors.Join(err, perr)
		}
		return err
	}
	if s.Mode != model.Apply {
		return nil
	}
	if err := s.mark(ctx, netboxID, t.name, MarkRemoved); err != nil {
		return err
	}
	s.saveInventory(ctx, inventoryOf(netboxID, t.name, nil, LibreNMSAbsent, 0, false, StateDeleted, nil, s.Mode))
	return s.resolveExit(ctx, netboxID)
}

// netdiscoTargets são os IPs que o Netdisco conhece do device saindo e que
// não estão em outro device: o atual e o de antes de uma troca de IP.
func (s *Service) netdiscoTargets(ctx context.Context, netboxID int, t target) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, ip := range []netip.Addr{t.netdiscoIP, t.oldNetdiscoIP} {
		if !ip.IsValid() || slices.Contains(out, ip) {
			continue
		}
		known, err := s.Topology.Known(ctx, ip)
		if err != nil {
			return nil, fmt.Errorf("ler o device no netdisco: %w", err)
		}
		if !known {
			continue
		}
		taken, err := s.ipTaken(ctx, netboxID, ip)
		if err != nil {
			return nil, err
		}
		if taken {
			s.Log.WarnContext(ctx, "IP do Netdisco agora é de outro device do netbox: não removido", "device", t.name, "ip", ip.String())
			continue
		}
		out = append(out, ip)
	}
	return out, nil
}

// resolveExit fecha as pendências do device que saiu: a da desativação, a
// da remoção e a de troca de IP.
func (s *Service) resolveExit(ctx context.Context, netboxID int) error {
	for _, k := range []string{PendingDisableFailed, PendingRemoveFailed, PendingIPChanged, PendingLibreNMSOrphan} {
		if err := s.Rec.ResolvePending(ctx, k, pendingKey(netboxID)); err != nil {
			return err
		}
	}
	return nil
}

// record grava a ação em provisioning_log e devolve o erro da ação, com
// contexto. Em dry-run, o resultado é skipped (R2).
func (s *Service) record(ctx context.Context, netboxID int, a Action, detail map[string]any, actErr error) error {
	if err := s.logOnly(ctx, netboxID, a, detail, actErr); err != nil {
		return errors.Join(actErr, err)
	}
	if actErr != nil {
		return fmt.Errorf("%s %s de %s: %w", a.Kind, a.Target, detail["device"], actErr)
	}
	return nil
}

// logOnly grava a ação em provisioning_log e devolve só o erro da gravação.
func (s *Service) logOnly(ctx context.Context, netboxID int, a Action, detail map[string]any, actErr error) error {
	result := ResultOK
	switch {
	case actErr != nil:
		result = ResultError
		detail["erro"] = actErr.Error()
	case s.Mode != model.Apply:
		result = ResultSkipped
	}
	e := LogEntry{NetBoxID: netboxID, Target: a.Target, Action: a.Kind, Mode: s.Mode, Result: result, Detail: detail}
	s.Log.InfoContext(ctx, "provisionamento", "device", detail["device"], "target", a.Target, "action", a.Kind, "mode", s.Mode, "result", result)
	if err := s.Rec.LogAction(ctx, e); err != nil {
		return fmt.Errorf("gravar provisioning_log: %w", err)
	}
	return nil
}
