package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

type fakeExportDB struct{ empty bool }

func (f fakeExportDB) LatestTopologySnapshot(context.Context) (store.LatestTopologySnapshotRow, error) {
	if f.empty {
		return store.LatestTopologySnapshotRow{}, pgx.ErrNoRows
	}
	raw, _ := json.Marshal(topology.Snapshot{
		Devices: []topology.Device{{Name: "RB-CENTRO-01", Site: "pop-centro", Role: "rb"}, {Name: "SW-CENTRO-01", Site: "pop-centro", Role: "sw"}},
		Links:   []topology.Link{{A: topology.End{Device: "RB-CENTRO-01", Interface: "ether1"}, B: topology.End{Device: "SW-CENTRO-01", Interface: "ge1"}, Cable: true, Observed: true}},
	})
	return store.LatestTopologySnapshotRow{Payload: raw}, nil
}

func (f fakeExportDB) GetVLANPath(_ context.Context, id int32) (store.GetVLANPathRow, error) {
	if f.empty || id != 10 {
		return store.GetVLANPathRow{}, pgx.ErrNoRows
	}
	p := vlanpath.Path{VLAN: 10, Status: vlanpath.StatusComplete,
		Origins: []model.VLANOrigin{{VLAN: 10, Device: "RB-CENTRO-01", Interface: "vlan10", Kind: model.OriginGateway}},
		Hops:    []vlanpath.Hop{{Device: "SW-CENTRO-01", InIf: "ge1", From: "RB-CENTRO-01", OutIf: "ether1", Tagged: true}}}
	hops, _ := json.Marshal(p.Hops)
	detail, _ := json.Marshal(p)
	return store.GetVLANPathRow{VlanID: 10, Status: string(p.Status), Hops: hops, Detail: detail}, nil
}

func TestExportGravaTopologiaEVLAN(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, writeExport(t.Context(), fakeExportDB{}, "dot", "", 0, "-", &out))
	assert.Contains(t, out.String(), "graph ")
	assert.Contains(t, out.String(), `"SW-CENTRO-01"`)

	out.Reset()
	require.NoError(t, writeExport(t.Context(), fakeExportDB{}, "dot", "", 10, "-", &out))
	assert.Contains(t, out.String(), "digraph ")

	file := filepath.Join(t.TempDir(), "vlan.drawio")
	out.Reset()
	require.NoError(t, writeExport(t.Context(), fakeExportDB{}, "drawio", "", 10, file, &out))
	assert.Contains(t, out.String(), "2 nós, 1 ligações")
	raw, err := os.ReadFile(file) // #nosec G304 -- arquivo do próprio teste
	require.NoError(t, err)
	assert.NoError(t, xml.Unmarshal(raw, new(struct{})))
}

func TestExportSemDadoOuPOPDesconhecido(t *testing.T) {
	var out bytes.Buffer
	for _, c := range []struct {
		db   fakeExportDB
		site string
		vlan int
	}{{fakeExportDB{empty: true}, "", 0}, {fakeExportDB{}, "", 99}, {fakeExportDB{}, "pop-sul", 0}} {
		err := writeExport(t.Context(), c.db, "dot", c.site, c.vlan, "-", &out)
		require.ErrorIs(t, err, errNothingToExport, "%+v", c)
	}
	assert.Empty(t, out.String())
}

func TestExportFlagsInvalidas(t *testing.T) {
	for _, args := range [][]string{
		{"--format", "svg"},
		{"--vlan", "0"},
		{"--vlan", "5000"},
		{"--vlan", "10", "--site", "pop-centro"},
		{"sobrando"},
	} {
		code, _, _ := runArgs(t, append([]string{"export"}, args...)...)
		assert.Equal(t, 2, code, "%v", args)
	}
}
