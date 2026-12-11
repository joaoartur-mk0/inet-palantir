package provision

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func sweepDev(id int, name, ip string) model.Device {
	return model.Device{Name: name, Status: StatusActive, Platform: "routeros-v7", Tags: []string{model.TagMonitor},
		MgmtIP: netip.MustParseAddr(ip), IDs: model.ExternalIDs{NetBox: id}}
}

func TestSweepAchaOQueFaltaEmCadaFerramenta(t *testing.T) {
	soLibre := sweepDev(1, "SO-LIBRE", "10.0.0.1")
	soND := sweepDev(2, "SO-ND", "10.0.0.2")
	nosDois := sweepDev(3, "NOS-DOIS", "10.0.0.3")
	nenhum := sweepDev(4, "NENHUM", "10.0.0.4")
	vinculado := sweepDev(5, "VINCULADO", "10.0.0.5")
	vinculado.IDs.LibreNMS = 55
	vinculado.IDs.NetdiscoIP = netip.MustParseAddr("10.9.9.5")
	porInterface := sweepDev(6, "POR-INTERFACE", "10.0.0.6")

	libre := &model.Observation{Devices: []model.Device{
		{Name: "a", MgmtIP: soLibre.MgmtIP, IDs: model.ExternalIDs{LibreNMS: 11}},
		{Name: "c", MgmtIP: nosDois.MgmtIP, IDs: model.ExternalIDs{LibreNMS: 33}},
		// O IP bate, mas o vínculo aponta para outro id: falta (o
		// provisionamento não cai para o IP com librenms_id).
		{Name: "e", MgmtIP: vinculado.MgmtIP, IDs: model.ExternalIDs{LibreNMS: 99}},
		{Name: "f", MgmtIP: porInterface.MgmtIP, IDs: model.ExternalIDs{LibreNMS: 66}},
	}}
	nd := &model.Observation{
		Devices: []model.Device{
			{Name: "b", MgmtIP: soND.MgmtIP},
			{Name: "c", MgmtIP: nosDois.MgmtIP},
			{Name: "e", MgmtIP: netip.MustParseAddr("10.9.9.5")},
			{Name: "f", MgmtIP: netip.MustParseAddr("172.16.0.6")},
		},
		IPs: []model.IPAddr{{Device: "f", Address: netip.MustParsePrefix("10.0.0.6/24")}},
	}
	got := Sweep([]model.Device{nenhum, nosDois, soND, soLibre, vinculado, porInterface}, libre, nd)
	assert.Equal(t, []Missing{
		{NetBoxID: 1, Name: "SO-LIBRE", Netdisco: true},
		{NetBoxID: 2, Name: "SO-ND", LibreNMS: true},
		{NetBoxID: 4, Name: "NENHUM", LibreNMS: true, Netdisco: true},
		{NetBoxID: 5, Name: "VINCULADO", LibreNMS: true},
	}, got)
}

func TestR7_SyncIgnoraDeviceSemPreRequisito(t *testing.T) {
	semTag := sweepDev(1, "SEM-TAG", "10.0.0.1")
	semTag.Tags = nil
	semPlatform := sweepDev(2, "SEM-PLATFORM", "10.0.0.2")
	semPlatform.Platform = ""
	semIP := sweepDev(3, "SEM-IP", "10.0.0.3")
	semIP.MgmtIP = netip.Addr{}
	planejado := sweepDev(4, "PLANEJADO", "10.0.0.4")
	planejado.Status = "planned"
	saindo := sweepDev(5, "SAINDO", "10.0.0.5")
	saindo.Status = StatusDecommissioning
	semID := sweepDev(0, "SEM-ID", "10.0.0.6")
	got := Sweep([]model.Device{semTag, semPlatform, semIP, planejado, saindo, semID}, &model.Observation{}, &model.Observation{})
	assert.Empty(t, got)
}

func TestSweepSemObservacao(t *testing.T) {
	got := Sweep([]model.Device{sweepDev(1, "A", "10.0.0.1")}, nil, nil)
	assert.Equal(t, []Missing{{NetBoxID: 1, Name: "A", LibreNMS: true, Netdisco: true}}, got)
}
