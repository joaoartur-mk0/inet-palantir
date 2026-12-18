package provision

import (
	"cmp"
	"net/netip"
	"slices"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// NoDeviceSNMP é o bloqueio do device sem credencial SNMP própria (R7).
const NoDeviceSNMP = "sem credencial SNMP no cadastro do device"

// Status do device no NetBox usados pela tabela 3.3.
const (
	StatusActive          = "active"
	StatusDecommissioning = "decommissioning"
)

// Target é a ferramenta provisionada.
type Target string

// Ferramentas provisionadas. NetBox só aparece nos marcos de saída.
const (
	LibreNMS     Target = "librenms"
	Netdisco     Target = "netdisco"
	TargetNetBox Target = "netbox"
)

// ActionKind é o que fazer numa ferramenta.
type ActionKind string

// Ações de provisionamento (coluna action de provisioning_log).
const (
	ActionEnsure   ActionKind = "ensure"   // cadastra no LibreNMS
	ActionEnable   ActionKind = "enable"   // reativa no LibreNMS
	ActionDisable  ActionKind = "disable"  // desativa no LibreNMS
	ActionDiscover ActionKind = "discover" // pede descoberta ao Netdisco
	ActionRemove   ActionKind = "remove"   // remove, só após a carência (R8)
	// ActionReAdd remove e cadastra de novo no LibreNMS com a credencial
	// SNMP nova do device (a API não troca a community de um device).
	ActionReAdd ActionKind = "readd"

	// Marcos de saída (target netbox), não ações nas ferramentas.
	MarkDecommission ActionKind = "decommission"  // o device passou a sair: início da carência
	MarkRestore      ActionKind = "restore"       // o device voltou
	MarkRemoved      ActionKind = "removed"       // remoção pedida, a conferir
	MarkRegistryKeep ActionKind = "registry_keep" // excluído fora do portal: fica nas ferramentas (R8)
)

// Action é uma ação numa ferramenta.
type Action struct {
	Target Target
	Kind   ActionKind
}

// LibreNMSState é a situação do device no LibreNMS.
type LibreNMSState int

// Situações no LibreNMS.
const (
	LibreNMSAbsent LibreNMSState = iota
	LibreNMSActive
	LibreNMSDisabled
)

// Current é a situação do device nas ferramentas, lida antes de decidir.
type Current struct {
	LibreNMS      LibreNMSState
	NetdiscoKnown bool
	// NetdiscoIP é o IP canônico do device no Netdisco quando conhecido
	// (pode diferir do pedido: o IP era alias de uma interface, ADR 0010).
	NetdiscoIP netip.Addr
}

// Input é o que a decisão precisa.
type Input struct {
	// Device é o estado atual no NetBox; nil quando foi excluído.
	Device  *model.Device
	Current Current
	// HasSNMP: o device tem credencial SNMP v1 ou v2c no cadastro,
	// necessária para cadastrar no LibreNMS (ADR 0010).
	HasSNMP bool
	// SNMPProblem diz por que não há SNMP utilizável (vazio = genérico).
	SNMPProblem string
	// SNMPChanged: a credencial SNMP do device mudou depois do cadastro no
	// LibreNMS (ADR 0010).
	SNMPChanged bool
}

// Decision é o resultado da tabela 3.3.
type Decision struct {
	Actions []Action
	// Blocked são os motivos pelos quais um device active não é (ou não é
	// todo) provisionado (R7). Viram pendência, não erro silencioso.
	Blocked []string
	// ScheduleRemoval: agendar a remoção para depois da carência (R8).
	ScheduleRemoval bool
}

// Prerequisites devolve o que falta num device active para provisioná-lo
// (R7): IP primário, platform e tag monitorar. Vazio = pode provisionar.
// Device em outro status não é provisionado nem vira pendência (tabela 3.3).
func Prerequisites(d model.Device) []string {
	var miss []string
	if !d.MgmtIP.IsValid() {
		miss = append(miss, "sem IP primário")
	}
	if d.Platform == "" {
		miss = append(miss, "sem platform")
	}
	if !slices.Contains(d.Tags, model.TagMonitor) {
		miss = append(miss, "sem a tag "+model.TagMonitor)
	}
	return miss
}

// Decide aplica a tabela 3.3 (docs/tecnico/provisionamento.md). É pura: lê
// só a entrada e não chama nada.
func Decide(in Input) Decision {
	var dec Decision
	registered := in.Current.LibreNMS != LibreNMSAbsent || in.Current.NetdiscoKnown
	switch {
	case in.Device == nil, in.Device.Status == StatusDecommissioning:
		// Excluído ou saindo: desativa já; remove só após a carência (R8).
		if in.Current.LibreNMS == LibreNMSActive {
			dec.Actions = append(dec.Actions, Action{LibreNMS, ActionDisable})
		}
		dec.ScheduleRemoval = registered
	case in.Device.Status == StatusActive:
		if miss := Prerequisites(*in.Device); len(miss) > 0 {
			dec.Blocked = miss
			return dec
		}
		switch {
		case in.Current.LibreNMS == LibreNMSDisabled:
			dec.Actions = append(dec.Actions, Action{LibreNMS, ActionEnable})
		case in.Current.LibreNMS == LibreNMSActive && in.HasSNMP && in.SNMPChanged:
			dec.Actions = append(dec.Actions, Action{LibreNMS, ActionReAdd})
		case in.Current.LibreNMS == LibreNMSAbsent && in.HasSNMP:
			dec.Actions = append(dec.Actions, Action{LibreNMS, ActionEnsure})
		case in.Current.LibreNMS == LibreNMSAbsent:
			dec.Blocked = append(dec.Blocked, "librenms: "+cmp.Or(in.SNMPProblem, NoDeviceSNMP))
		}
		if !in.Current.NetdiscoKnown {
			dec.Actions = append(dec.Actions, Action{Netdisco, ActionDiscover})
		}
	}
	// planned, staged, inventory, offline, failed: nada muda.
	return dec
}

// DecideRemoval decide a remoção agendada, depois da carência (R8): só se o
// device continua saindo (decommissioning) ou foi excluído do NetBox. Se
// voltou para outro status, nada é removido.
func DecideRemoval(in Input) []Action {
	if in.Device != nil && in.Device.Status != StatusDecommissioning {
		return nil
	}
	var acts []Action
	if in.Current.LibreNMS != LibreNMSAbsent {
		acts = append(acts, Action{LibreNMS, ActionRemove})
	}
	if in.Current.NetdiscoKnown {
		acts = append(acts, Action{Netdisco, ActionRemove})
	}
	return acts
}
