package store_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func TestInventarioDeProvisionamento(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	ip := netip.MustParseAddr("192.0.2.10")
	save := func(state string, attempted bool) store.SaveDeviceInventoryRow {
		t.Helper()
		row, err := q.SaveDeviceInventory(ctx, store.SaveDeviceInventoryParams{NetboxID: 42, Name: "SW-01", PrimaryIp: &ip,
			Platform: "huawei-vrp", NetboxStatus: "active", Monitored: true, State: state, Reasons: []string{"motivo"},
			Librenms: "ausente", NetdiscoKnown: false, Mode: "apply", Attempted: attempted})
		require.NoError(t, err)
		return row
	}

	r := save("aguardando", true)
	assert.Empty(t, r.PreviousState, "device novo no inventário")
	assert.EqualValues(t, 1, r.Attempts)
	r = save("aguardando", true)
	assert.Equal(t, "aguardando", r.PreviousState)
	assert.EqualValues(t, 2, r.Attempts, "tentativas seguidas")
	require.NoError(t, q.SetInventoryRetry(ctx, store.SetInventoryRetryParams{NetboxID: 42,
		NextAttemptAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}))
	r = save("falhou", true)
	assert.EqualValues(t, 3, r.Attempts)
	got, err := q.GetDeviceInventory(ctx, 42)
	require.NoError(t, err)
	assert.False(t, got.NextAttemptAt.Valid, "nova tentativa desagenda; o retry agenda de novo")

	// A varredura não apaga o motivo de quem falta numa ferramenta...
	obs := store.ObserveDeviceInventoryParams{NetboxID: 42, Name: "SW-01", PrimaryIp: &ip, Platform: "huawei-vrp", NetboxStatus: "active",
		Monitored: true, State: "aguardando", Reasons: []string{"LibreNMS: ausente"}, Librenms: "ausente"}
	require.NoError(t, q.ObserveDeviceInventory(ctx, obs))
	got, err = q.GetDeviceInventory(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, "falhou", got.State)
	assert.EqualValues(t, 3, got.Attempts)
	// ...mas grava o que ela conhece sozinha, e zera as tentativas.
	obs.State, obs.Reasons, obs.Librenms, obs.NetdiscoKnown, obs.Overwrite = "provisionado", []string{}, "ativo", true, true
	require.NoError(t, q.ObserveDeviceInventory(ctx, obs))
	got, err = q.GetDeviceInventory(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, "provisionado", got.State)
	assert.Zero(t, got.Attempts)

	r = save("provisionado", true)
	assert.Zero(t, r.Attempts, "provisionado não conta tentativa")

	// Device novo pela varredura entra mesmo sem Overwrite.
	ip2 := netip.MustParseAddr("192.0.2.11")
	require.NoError(t, q.ObserveDeviceInventory(ctx, store.ObserveDeviceInventoryParams{NetboxID: 43, Name: "SW-02", PrimaryIp: &ip2,
		State: "aguardando", Reasons: []string{"Netdisco: ainda não descobriu"}, Librenms: "ativo"}))
	n, err := q.MarkInventoryDeleted(ctx, store.MarkInventoryDeletedParams{Present: []int32{42}, Before: pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true}})
	require.NoError(t, err)
	assert.Zero(t, n, "gravado depois do começo do ciclo: não é marcado excluído")
	n, err = q.MarkInventoryDeleted(ctx, store.MarkInventoryDeletedParams{Present: []int32{42}, Before: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	got, err = q.GetDeviceInventory(ctx, 43)
	require.NoError(t, err)
	assert.Equal(t, "excluido", got.State)

	_, err = q.SaveDeviceInventory(ctx, store.SaveDeviceInventoryParams{NetboxID: 44, Name: "X", State: "inventado", Reasons: []string{}})
	require.Error(t, err, "estado fora da lista")

	counts, err := q.CountDeviceInventory(ctx)
	require.NoError(t, err)
	assert.Len(t, counts, 2)
	list, err := q.ListDeviceInventory(ctx, store.ListDeviceInventoryParams{MaxRows: 500})
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "SW-02", list[0].Name, "excluido antes de provisionado")
}
