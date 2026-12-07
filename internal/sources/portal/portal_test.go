package portal

import (
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

var at = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

func TestDefaultName(t *testing.T) {
	assert.Equal(t, "DEV-10-0-0-1", DefaultName(netip.MustParseAddr("10.0.0.1")))
	assert.Equal(t, "DEV-2001-DB8--1", DefaultName(netip.MustParseAddr("2001:db8::1")))
}

func TestSoODeviceQueNinguemEnxergaEntraNaVisao(t *testing.T) {
	devs := []Device{
		{IP: netip.MustParseAddr("10.0.0.1"), Name: "SW-NOVO", Platform: "huawei-vrp", Profile: "p"},
		{IP: netip.MustParseAddr("10.0.0.2")},                             // visto como IP de gerência
		{IP: netip.MustParseAddr("10.0.0.3"), Name: "nome-do-formulario"}, // visto numa interface
	}
	others := []*model.Observation{{
		Source:  model.OriginNetdisco,
		Devices: []model.Device{{Name: "SW-VISTO", MgmtIP: netip.MustParseAddr("10.0.0.2")}},
		IPs:     []model.IPAddr{{Device: "RB", Interface: "ether1", Address: netip.MustParsePrefix("10.0.0.3/24")}},
	}}
	obs := Observation(devs, others, at)
	require.NotNil(t, obs)
	assert.Equal(t, model.OriginPortal, obs.Source)
	require.Len(t, obs.Devices, 1, "o observado vence o cadastro (ADR 0006)")
	d := obs.Devices[0]
	assert.Equal(t, "SW-NOVO", d.Name)
	assert.Equal(t, "huawei-vrp", d.Platform)
	assert.Equal(t, netip.MustParseAddr("10.0.0.1"), d.MgmtIP)
	assert.Equal(t, []model.Interface{{Device: "SW-NOVO", Name: MgmtInterface, Type: "propVirtual", Description: importer.MgmtDescription}}, obs.Interfaces)
	require.Len(t, obs.IPs, 1)
	assert.Equal(t, netip.MustParsePrefix("10.0.0.1/32"), obs.IPs[0].Address, "o IP fica na interface mgmt, para virar primário")
	assert.Equal(t, MgmtInterface, obs.IPs[0].Interface)
}

func TestSemNomeUsaODoIPENadaSobrandoDevolveNil(t *testing.T) {
	obs := Observation([]Device{{IP: netip.MustParseAddr("10.0.0.9")}}, nil, at)
	require.NotNil(t, obs)
	assert.Equal(t, "DEV-10-0-0-9", obs.Devices[0].Name)

	assert.Nil(t, Observation(nil, nil, at))
	assert.Nil(t, Observation([]Device{{}}, nil, at), "IP inválido não entra")
}

func TestDeclaredPorIP(t *testing.T) {
	ip := netip.MustParseAddr("10.0.0.1")
	got := Declared([]Device{{IP: ip, Site: "s", Role: "r", Profile: "p", Description: "d", By: "chefe"}, {}})
	assert.Equal(t, map[netip.Addr]importer.Declared{ip: {Site: "s", Role: "r", Profile: "p", Description: "d", By: "chefe"}}, got)
}
