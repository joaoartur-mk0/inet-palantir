package provision

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

func recorderDeTeste(t *testing.T) (context.Context, StoreRecorder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := store.Connect(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = store.Migrate(ctx, pool)
	require.NoError(t, err)
	return ctx, StoreRecorder{Q: store.New(pool)}
}

func TestIDMapPorNetBoxIDComNomeRepetido(t *testing.T) {
	ctx, r := recorderDeTeste(t)
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	// O mesmo nome em dois sites: um não sobrescreve o vínculo do outro.
	require.NoError(t, r.SaveIDs(ctx, "sw1", model.ExternalIDs{NetBox: 10, LibreNMS: 100, NetdiscoIP: a}))
	require.NoError(t, r.SaveIDs(ctx, "sw1", model.ExternalIDs{NetBox: 20, LibreNMS: 200, NetdiscoIP: b}))
	// Renomeado: continua na mesma linha, pelo netbox_id.
	require.NoError(t, r.SaveIDs(ctx, "sw1-novo", model.ExternalIDs{NetBox: 10, LibreNMS: 101}))

	_, ids, ok, err := r.IDsByNetBoxID(ctx, 10)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, model.ExternalIDs{NetBox: 10, LibreNMS: 101, NetdiscoIP: a}, ids)
	_, ids, ok, err = r.IDsByNetBoxID(ctx, 20)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, model.ExternalIDs{NetBox: 20, LibreNMS: 200, NetdiscoIP: b}, ids)
}

func TestMarcoDeSaidaNoBanco(t *testing.T) {
	ctx, r := recorderDeTeste(t)
	_, _, ok, err := r.LastMarker(ctx, 42, model.Apply)
	require.NoError(t, err)
	assert.False(t, ok)
	for _, m := range []ActionKind{MarkDecommission, MarkRestore, MarkDecommission} {
		require.NoError(t, r.LogAction(ctx, LogEntry{NetBoxID: 42, Target: TargetNetBox, Action: m, Mode: model.Apply, Result: ResultOK}))
	}
	// Uma ação numa ferramenta não é marco.
	require.NoError(t, r.LogAction(ctx, LogEntry{NetBoxID: 42, Target: LibreNMS, Action: ActionDisable, Mode: model.Apply, Result: ResultOK}))
	mark, at, ok, err := r.LastMarker(ctx, 42, model.Apply)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, MarkDecommission, mark)
	assert.WithinDuration(t, time.Now(), at, time.Minute)
	_, _, ok, err = r.LastMarker(ctx, 42, model.DryRun)
	require.NoError(t, err)
	assert.False(t, ok, "marco de apply não vale para dry-run, e vice-versa")

	// id_map: outro device com o mesmo librenms_id.
	require.NoError(t, r.SaveIDs(ctx, "a", model.ExternalIDs{NetBox: 1, LibreNMS: 9}))
	require.NoError(t, r.SaveIDs(ctx, "b", model.ExternalIDs{NetBox: 2, LibreNMS: 9}))
	others, err := r.OtherDevicesWithLibreNMSID(ctx, 9, 1)
	require.NoError(t, err)
	assert.Equal(t, []int{2}, others)
}

func TestConsultasDoCicloDeSaidaNoBanco(t *testing.T) {
	ctx, r := recorderDeTeste(t)
	log := func(target Target, action ActionKind) {
		t.Helper()
		require.NoError(t, r.LogAction(ctx, LogEntry{NetBoxID: 42, Target: target, Action: action, Mode: model.Apply, Result: ResultOK}))
	}
	log(Netdisco, ActionDiscover)
	first, err := r.FirstDiscover(ctx, 42)
	require.NoError(t, err)
	assert.True(t, first, "primeiro discover")
	log(Netdisco, ActionDiscover)
	first, err = r.FirstDiscover(ctx, 42)
	require.NoError(t, err)
	assert.False(t, first, "repetido no mesmo ciclo")

	// Saída: decommission, dois pedidos de remoção; depois volta e redescobre.
	log(TargetNetBox, MarkDecommission)
	log(TargetNetBox, MarkRemoved)
	log(TargetNetBox, MarkRemoved)
	n, err := r.CountRemovedSinceExit(ctx, 42, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	n, err = r.CountRemovedSinceExit(ctx, 42, model.DryRun)
	require.NoError(t, err)
	assert.Zero(t, n, "por modo")
	log(TargetNetBox, MarkRestore)
	log(Netdisco, ActionDiscover)
	first, err = r.FirstDiscover(ctx, 42)
	require.NoError(t, err)
	assert.True(t, first, "primeiro discover do novo ciclo")
	log(TargetNetBox, MarkDecommission)
	n, err = r.CountRemovedSinceExit(ctx, 42, model.Apply)
	require.NoError(t, err)
	assert.Zero(t, n, "nova saída zera a contagem")
}
