package store_test

import (
	"net/netip"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func ptr(s string) *string { return &s }

func TestDevicesDoPortal(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	ip := netip.MustParseAddr("10.0.0.10")

	d, err := q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: ip, Name: ptr("SW-NOVO"), CredentialProfile: ptr("padrao-huawei"), UserName: "chefe"})
	require.NoError(t, err)
	assert.Equal(t, "chefe", d.CreatedBy)
	assert.Equal(t, "chefe", d.UpdatedBy)
	assert.Nil(t, d.Site)

	// O mesmo IP não entra duas vezes enquanto o cadastro está ativo (R3).
	_, err = q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: ip, CredentialProfile: ptr("x"), UserName: "outro"})
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "23505", pgErr.Code)

	up, err := q.UpdatePortalDevice(ctx, store.UpdatePortalDeviceParams{ID: d.ID, MgmtIp: ip, Name: ptr("SW-NOVO"), Site: ptr("centro"),
		UserName: "outro"})
	require.NoError(t, err)
	assert.Equal(t, "centro", *up.Site)
	assert.Equal(t, "outro", up.UpdatedBy)
	assert.Equal(t, "chefe", up.CreatedBy)
	assert.Equal(t, "padrao-huawei", *up.CredentialProfile, "a edição não perde o perfil antigo antes da cópia")
	assert.False(t, up.OwnedAt.Valid, "pendente: o baseline vem quando o device for criado")

	require.NoError(t, q.SetPortalDeviceNetBoxID(ctx, store.SetPortalDeviceNetBoxIDParams{ID: d.ID, NetboxID: new(int32(42))}))
	up, err = q.UpdatePortalDevice(ctx, store.UpdatePortalDeviceParams{ID: d.ID, MgmtIp: ip, Name: ptr("SW-NOVO-2"), Site: ptr("centro"),
		UserName: "outro"})
	require.NoError(t, err)
	assert.True(t, up.OwnedAt.Valid, "editado pelo portal depois de criado: o baseline não o sobrescreve")
	active, err := q.ListActivePortalDevices(ctx)
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.EqualValues(t, 42, *active[0].NetboxID)

	// Retirar tira da fonte, mas a linha fica (R4); o IP pode voltar.
	r, err := q.RetirePortalDevice(ctx, store.RetirePortalDeviceParams{ID: d.ID, UserName: ptr("chefe")})
	require.NoError(t, err)
	assert.True(t, r.RetiredAt.Valid)
	_, err = q.RetirePortalDevice(ctx, store.RetirePortalDeviceParams{ID: d.ID, UserName: ptr("chefe")})
	assert.Error(t, err, "retirar de novo não acha linha ativa")
	_, err = q.UpdatePortalDevice(ctx, store.UpdatePortalDeviceParams{ID: d.ID, MgmtIp: ip, UserName: "chefe"})
	assert.Error(t, err, "retirado não se edita")
	active, err = q.ListActivePortalDevices(ctx)
	require.NoError(t, err)
	assert.Empty(t, active)

	_, err = q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: ip, CredentialProfile: ptr("padrao-huawei"), UserName: "chefe"})
	require.NoError(t, err)
	all, err := q.ListPortalDevices(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.False(t, all[0].RetiredAt.Valid, "ativos primeiro")
}

func TestCadastroCamposDoPortalPontoDePartida(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)
	id := int32(7)

	adopted, err := q.CreateRegistryDevice(ctx, store.CreateRegistryDeviceParams{MgmtIp: netip.MustParseAddr("10.0.0.7"), Name: ptr("SW-7"),
		Origin: "netbox", NetboxID: &id, UserName: "palantir:ciclo", Owned: true})
	require.NoError(t, err)
	assert.True(t, adopted.OwnedAt.Valid, "o adotado nasce com os valores do NetBox")

	old, err := q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: netip.MustParseAddr("10.0.0.8"), Name: ptr("ANTIGO"), UserName: "chefe"})
	require.NoError(t, err)
	assert.False(t, old.OwnedAt.Valid)

	n, err := q.SetPortalDeviceBaseline(ctx, store.SetPortalDeviceBaselineParams{Name: ptr("DO-NETBOX"), Site: ptr("pop-sul"),
		Monitored: true, UserName: "palantir:ciclo", ID: old.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	// Uma vez só: dali em diante o cadastro decide.
	n, err = q.SetPortalDeviceBaseline(ctx, store.SetPortalDeviceBaselineParams{Name: ptr("OUTRO"), UserName: "palantir:ciclo", ID: old.ID})
	require.NoError(t, err)
	assert.Zero(t, n)
	rows, err := q.ListActivePortalDevices(ctx)
	require.NoError(t, err)
	for _, r := range rows {
		if r.ID == old.ID {
			assert.Equal(t, "DO-NETBOX", *r.Name)
			assert.True(t, r.OwnedAt.Valid)
		}
	}
}

func TestMatrizDeSincronizacao(t *testing.T) {
	ctx, pool := novoPool(t)
	_, err := store.Migrate(ctx, pool)
	require.NoError(t, err)
	q := store.New(pool)

	linked, err := q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: netip.MustParseAddr("10.0.1.1"), Name: ptr("SW-A"), Monitored: true, UserName: "chefe"})
	require.NoError(t, err)
	require.NoError(t, q.SetPortalDeviceNetBoxID(ctx, store.SetPortalDeviceNetBoxIDParams{ID: linked.ID, NetboxID: new(int32(21))}))
	_, err = q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: netip.MustParseAddr("10.0.1.2"), UserName: "chefe"})
	require.NoError(t, err)
	for _, inv := range []store.SaveDeviceInventoryParams{
		{NetboxID: 21, Name: "SW-A", State: "provisionado", Librenms: "ativo", NetdiscoKnown: true, Reasons: []string{}},
		{NetboxID: 22, Name: "SO-NETBOX", State: "nao_monitorado", Librenms: "ausente", Reasons: []string{}},
		{NetboxID: 23, Name: "APAGADO", State: "excluido", Librenms: "ausente", Reasons: []string{}},
	} {
		_, err := q.SaveDeviceInventory(ctx, inv)
		require.NoError(t, err)
	}

	rows, err := q.ListSyncMatrix(ctx, 100)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	byIP := map[string]store.ListSyncMatrixRow{}
	for _, r := range rows {
		byIP[r.MgmtIp.String()] = r
	}
	a := byIP["10.0.1.1"]
	require.NotNil(t, a.State)
	assert.Equal(t, "provisionado", *a.State)
	assert.True(t, *a.NetdiscoKnown)
	assert.Nil(t, byIP["10.0.1.2"].State, "sem device no NetBox, sem inventário")

	outside, err := q.ListInventoryOutsideRegistry(ctx, 100)
	require.NoError(t, err)
	require.Len(t, outside, 1, "excluído e ligado ao cadastro não entram")
	assert.Equal(t, "SO-NETBOX", outside[0].Name)
}
