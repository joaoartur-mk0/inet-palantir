package vlanpath

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func findings(v *model.View) []Finding {
	return Findings(v, Compute(v, nil))
}

func ofKind(fs []Finding, kind string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

func TestCaminhoSemProblemaNaoGeraFinding(t *testing.T) {
	assert.Empty(t, findings(cadeia()))
}

func TestFindingVLANNaoPermitidaDoOutroLado(t *testing.T) {
	v := cadeia()
	v.Interfaces[3] = trunk("SW1", "ge2", 20) // SW1 não deixa a 10 ir para o SW2
	fs := ofKind(findings(v), KindNotAllowed)
	// A 10 do SW2 não passa no SW1 e a 20 do SW1 não passa no SW2.
	require.Len(t, fs, 2)
	assert.Equal(t, "vlan:20|SW1|ge2|SW2|ge1", fs[1].ObjectKey)
	f := fs[0]
	assert.Equal(t, SeverityWarning, f.Severity)
	assert.Equal(t, "vlan:10|SW1|ge2|SW2|ge1", f.ObjectKey)
	assert.Equal(t, FindingOrigin, f.Detail.Origem)
	assert.EqualValues(t, 10, f.Detail.VLAN)
	assert.Contains(t, f.Detail.Texto, "não é permitida em SW1|ge2")
	// Com a 10 liberada no SW1, sobra só a 20.
	v.Interfaces[3] = trunk("SW1", "ge2", 10, 20)
	fs = ofKind(findings(v), KindNotAllowed)
	require.Len(t, fs, 1)
	assert.Equal(t, "vlan:20|SW1|ge2|SW2|ge1", fs[0].ObjectKey)
}

func TestPontaSemDadoDeVLANNaoGeraVLANNaoPermitida(t *testing.T) {
	v := cadeia()
	v.Interfaces[4] = model.Interface{Device: "SW2", Name: "ge1"} // não informa
	assert.Empty(t, ofKind(findings(v), KindNotAllowed))
}

func TestFindingNativaDiferente(t *testing.T) {
	v := cadeia()
	v.Interfaces[2] = model.Interface{Device: "SW1", Name: "ge1", Mode: model.ModeTagged, NativeVLAN: vid(1), TaggedVLANs: []uint16{10}}
	v.Interfaces[1] = model.Interface{Device: "RB", Name: "ether1", Mode: model.ModeTagged, NativeVLAN: vid(99), TaggedVLANs: []uint16{10}}
	fs := ofKind(findings(v), KindNativeMismatch)
	require.Len(t, fs, 1)
	assert.Equal(t, "RB|ether1|SW1|ge1", fs[0].ObjectKey)
	assert.EqualValues(t, 99, fs[0].Detail.NativeA)
	assert.EqualValues(t, 1, fs[0].Detail.NativeB)
	// Nativa igual nas duas pontas não é finding.
	v.Interfaces[1].NativeVLAN = vid(1)
	assert.Empty(t, ofKind(findings(v), KindNativeMismatch))
}

func TestFindingVLANSemOrigem(t *testing.T) {
	v := cadeia()
	v.IPs = nil
	fs := ofKind(findings(v), KindNoOrigin)
	require.Len(t, fs, 1)
	assert.Equal(t, SeverityInfo, fs[0].Severity)
	assert.Equal(t, "vlan:10", fs[0].ObjectKey)
	// VLAN só numa porta solta (sem enlace) não gera finding.
	v.Interfaces = append(v.Interfaces, access("SW2", "ge9", 300))
	assert.Len(t, ofKind(findings(v), KindNoOrigin), 1)
}

func TestFindingMultiplasOrigens(t *testing.T) {
	v := cadeia()
	v.Interfaces = append(v.Interfaces, model.Interface{Device: "SW2", Name: "Vlanif10"})
	v.IPs = append(v.IPs, gw("SW2", "Vlanif10", "10.10.0.2/24"))
	fs := ofKind(findings(v), KindMultiOrigin)
	require.Len(t, fs, 1)
	assert.Equal(t, SeverityWarning, fs[0].Severity)
	assert.Equal(t, []string{"RB", "SW2"}, fs[0].Detail.Devices)
}

func TestFindingLaco(t *testing.T) {
	v := cadeia()
	v.Interfaces = append(v.Interfaces, trunk("SW2", "ge2", 10), trunk("RB", "ether2", 10))
	v.Links = append(v.Links, link("SW2", "ge2", "RB", "ether2"))
	fs := ofKind(findings(v), KindLoop)
	require.Len(t, fs, 1)
	assert.Equal(t, SeverityInfo, fs[0].Severity)
	assert.Equal(t, []string{"RB", "SW1", "SW2"}, fs[0].Detail.Devices)
}

func TestFindingsDeterministicos(t *testing.T) {
	v := cadeia()
	v.Interfaces[3] = trunk("SW1", "ge2", 20)
	v.IPs = nil
	a := findings(v)
	// Enlace informado ao contrário e em outra ordem: mesmas chaves (R3).
	v.Links[1] = link("SW2", "ge1", "SW1", "ge2")
	v.Links[0], v.Links[1] = v.Links[1], v.Links[0]
	assert.Equal(t, a, findings(v))
	for _, k := range []string{KindNotAllowed, KindNoOrigin} {
		assert.NotEmpty(t, ofKind(a, k), k)
	}
}

func TestPortaSoComPVIDNaoGeraVLANNaoPermitida(t *testing.T) {
	v := cadeia()
	// SW2 sem port_vlans: o Netdisco só informa a PVID (sem modo).
	v.Interfaces[4] = model.Interface{Device: "SW2", Name: "ge1", NativeVLAN: vid(1)}
	assert.Empty(t, ofKind(findings(v), KindNotAllowed))
}

func TestListaDeDevicesDoFindingELimitada(t *testing.T) {
	v := &model.View{}
	for i := range 30 {
		a, b := fmt.Sprintf("SW%02d", i), fmt.Sprintf("SW%02d", i+1)
		v.Interfaces = append(v.Interfaces, trunk(a, "up", 10), trunk(b, "down", 10))
		v.Links = append(v.Links, link(a, "up", b, "down"))
	}
	fs := ofKind(findings(v), KindNoOrigin)
	require.Len(t, fs, 1)
	assert.Len(t, fs[0].Detail.Devices, maxDevices)
	assert.Equal(t, 31, fs[0].Detail.Total)
}
