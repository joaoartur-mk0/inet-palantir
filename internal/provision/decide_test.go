package provision

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func deviceOK() *model.Device {
	return &model.Device{
		Name: "SW-TESTE-01", Status: StatusActive, Platform: "huawei-vrp",
		MgmtIP: netip.MustParseAddr("192.0.2.10"), Tags: []string{model.TagMonitor},
		CredentialProfile: "padrao", IDs: model.ExternalIDs{NetBox: 42},
	}
}

func with(f func(d *model.Device)) *model.Device {
	d := deviceOK()
	f(d)
	return d
}

// Um caso por linha da tabela 3.3 (decisão de 2026-11-23, docs/tecnico/provisionamento.md).
func TestDecideTabela33(t *testing.T) {
	ausente := Current{}
	monitorado := Current{LibreNMS: LibreNMSActive, NetdiscoKnown: true}
	desativado := Current{LibreNMS: LibreNMSDisabled, NetdiscoKnown: true}
	casos := []struct {
		nome    string
		in      Input
		actions []Action
		blocked []string
		remover bool
	}{
		{"active com R7, ainda não cadastrado", Input{Device: deviceOK(), Current: ausente, HasSNMP: true},
			[]Action{{LibreNMS, ActionEnsure}, {Netdisco, ActionDiscover}}, nil, false},
		{"active com R7, já cadastrado", Input{Device: deviceOK(), Current: monitorado, HasSNMP: true}, nil, nil, false},
		{"active com R7, desativado no librenms", Input{Device: deviceOK(), Current: desativado, HasSNMP: true},
			[]Action{{LibreNMS, ActionEnable}}, nil, false},
		{"active com R7, só no librenms", Input{Device: deviceOK(), Current: Current{LibreNMS: LibreNMSActive}, HasSNMP: true},
			[]Action{{Netdisco, ActionDiscover}}, nil, false},
		{"active sem tag monitorar", Input{Device: with(func(d *model.Device) { d.Tags = nil }), HasSNMP: true},
			nil, []string{"sem a tag monitorar"}, false},
		{"active sem IP primário", Input{Device: with(func(d *model.Device) { d.MgmtIP = netip.Addr{} }), HasSNMP: true},
			nil, []string{"sem IP primário"}, false},
		{"active sem platform", Input{Device: with(func(d *model.Device) { d.Platform = "" }), HasSNMP: true},
			nil, []string{"sem platform"}, false},
		{"active sem SNMP no credential_profile: só o netdisco", Input{Device: deviceOK(), Current: ausente},
			[]Action{{Netdisco, ActionDiscover}}, []string{`librenms: credential_profile "padrao" sem snmp em secrets.yaml`}, false},
		{"planned", Input{Device: with(func(d *model.Device) { d.Status = "planned" }), Current: ausente, HasSNMP: true}, nil, nil, false},
		{"staged", Input{Device: with(func(d *model.Device) { d.Status = "staged" }), Current: ausente, HasSNMP: true}, nil, nil, false},
		{"inventory", Input{Device: with(func(d *model.Device) { d.Status = "inventory" }), Current: ausente, HasSNMP: true}, nil, nil, false},
		{"offline continua monitorado", Input{Device: with(func(d *model.Device) { d.Status = "offline" }), Current: monitorado, HasSNMP: true}, nil, nil, false},
		{"failed continua monitorado", Input{Device: with(func(d *model.Device) { d.Status = "failed" }), Current: monitorado, HasSNMP: true}, nil, nil, false},
		{"decommissioning monitorado", Input{Device: with(func(d *model.Device) { d.Status = StatusDecommissioning }), Current: monitorado},
			[]Action{{LibreNMS, ActionDisable}}, nil, true},
		{"decommissioning já desativado", Input{Device: with(func(d *model.Device) { d.Status = StatusDecommissioning }), Current: desativado},
			nil, nil, true},
		{"decommissioning em lugar nenhum", Input{Device: with(func(d *model.Device) { d.Status = StatusDecommissioning }), Current: ausente},
			nil, nil, false},
		{"device excluído do netbox", Input{Current: monitorado}, []Action{{LibreNMS, ActionDisable}}, nil, true},
		{"device excluído que não estava em lugar nenhum", Input{Current: ausente}, nil, nil, false},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			got := Decide(c.in)
			assert.Equal(t, c.actions, got.Actions)
			assert.Equal(t, c.blocked, got.Blocked)
			assert.Equal(t, c.remover, got.ScheduleRemoval)
		})
	}
}

func TestR7_SoProvisionaComTodosOsPrerequisitos(t *testing.T) {
	d := with(func(d *model.Device) { d.Tags = nil; d.Platform = ""; d.MgmtIP = netip.Addr{} })
	got := Decide(Input{Device: d, HasSNMP: true})
	assert.Empty(t, got.Actions, "nada é chamado sem os pré-requisitos")
	assert.Equal(t, []string{"sem IP primário", "sem platform", "sem a tag monitorar"}, got.Blocked)
	assert.Empty(t, Prerequisites(*deviceOK()))
}

func TestR8_RemocaoSoAposCarenciaEComDeviceAindaSaindo(t *testing.T) {
	monitorado := Current{LibreNMS: LibreNMSDisabled, NetdiscoKnown: true}
	all := []Action{{LibreNMS, ActionRemove}, {Netdisco, ActionRemove}}
	assert.Equal(t, all, DecideRemoval(Input{Device: with(func(d *model.Device) { d.Status = StatusDecommissioning }), Current: monitorado}))
	assert.Equal(t, all, DecideRemoval(Input{Current: monitorado}), "excluído do netbox")
	// Voltou para active durante a carência: nada é removido.
	assert.Empty(t, DecideRemoval(Input{Device: deviceOK(), Current: monitorado}))
	assert.Equal(t, []Action{{Netdisco, ActionRemove}}, DecideRemoval(Input{Current: Current{NetdiscoKnown: true}}))
	assert.Empty(t, DecideRemoval(Input{}))
}
