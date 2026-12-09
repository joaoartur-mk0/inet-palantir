package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func TestR3_CaminhosDeVLANTrocadosSemDuplicar(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	first := `[{"vlan":10,"name":"clientes","status":"complete","hops":[{"device":"SW1","in_if":"ge1","from":"RB","out_if":"ether1","tagged":true}]},
		{"vlan":20,"status":"no_origin","hops":[],"unreached":["SW1"]}]`
	require.NoError(t, q.ReplaceVLANPaths(ctx, []byte(first)))
	require.NoError(t, q.ReplaceVLANPaths(ctx, []byte(first)), "o mesmo ciclo de novo não duplica")
	rows, err := q.ListVLANPaths(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 10, rows[0].VlanID)
	assert.Equal(t, "complete", rows[0].Status)
	assert.JSONEq(t, `[{"device":"SW1","in_if":"ge1","from":"RB","out_if":"ether1","tagged":true}]`, string(rows[0].Hops))
	assert.JSONEq(t, `{"vlan":10,"name":"clientes","status":"complete"}`, string(rows[0].Detail))

	// O ciclo seguinte sem a VLAN 20: ela sai, a 10 é regravada.
	require.NoError(t, q.ReplaceVLANPaths(ctx, []byte(`[{"vlan":10,"status":"broken","hops":[],"unreached":["SW2"]}]`)))
	rows, err = q.ListVLANPaths(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "broken", rows[0].Status)
	assert.JSONEq(t, `[]`, string(rows[0].Hops))

	// Outro grupo de VLAN não é apagado pela troca do grupo global.
	_, err = pool.Exec(ctx, `INSERT INTO vlan_paths (vlan_id, vlan_group, status, hops) VALUES (30, 'outro', 'complete', '[]')`)
	require.NoError(t, err)
	require.NoError(t, q.ReplaceVLANPaths(ctx, []byte(`[]`)))
	var others int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM vlan_paths WHERE vlan_group = 'outro'`).Scan(&others))
	assert.Equal(t, 1, others)

	rows, err = q.ListVLANPaths(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestCaminhoEFindingsDeUmaVLAN(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	require.NoError(t, q.ReplaceVLANPaths(ctx, []byte(`[{"vlan":10,"name":"clientes","status":"partial","hops":[{"device":"SW1","in_if":"ge1","from":"RB","out_if":"ether1","tagged":true}],"reasons":["x"]}]`)))

	row, err := q.GetVLANPath(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, "partial", row.Status)
	assert.JSONEq(t, `{"vlan":10,"name":"clientes","status":"partial","reasons":["x"]}`, string(row.Detail))
	_, err = q.GetVLANPath(ctx, 20)
	require.Error(t, err, "VLAN sem caminho")

	f := func(kind, sev, key, detail string) {
		require.NoError(t, q.UpsertFinding(ctx, store.UpsertFindingParams{Kind: kind, Severity: sev, ObjectKey: key, Detail: []byte(detail)}))
	}
	f("vlan_loop", "info", "vlan:10", `{"origem":"vlanpath","vlan":10}`)
	f("vlan_not_allowed", "warning", "vlan:10|A|1|B|2", `{"origem":"vlanpath","vlan":10}`)
	f("vlan_no_origin", "info", "vlan:100", `{"origem":"vlanpath","vlan":100}`)
	f("collect_failed", "warning", "RB", `{"origem":"import","vlan":10}`)
	got, err := q.FindingsByVLAN(ctx, "10")
	require.NoError(t, err)
	require.Len(t, got, 2, "só os de VLAN da VLAN 10 (não a 100 nem o collect_failed)")
	assert.Equal(t, "vlan_not_allowed", got[0].Kind, "os mais graves primeiro")
}
