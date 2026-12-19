package netdiscoauth

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

func dbStore(t *testing.T) (context.Context, DBStore) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := store.Connect(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = store.Migrate(ctx, pool)
	require.NoError(t, err)
	h, err := secretbox.Generate()
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "master.key")
	require.NoError(t, secretbox.WriteFile(p, h))
	k, err := secretbox.LoadFile(p)
	require.NoError(t, err)
	return ctx, DBStore{Pool: pool, Creds: confstore.DeviceCredentials{Pool: pool, Key: k}}
}

func cadastro(ctx context.Context, t *testing.T, pool *pgxpool.Pool, ip string, monitored bool, netboxID int32) int64 {
	t.Helper()
	q := store.New(pool)
	d, err := q.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: netip.MustParseAddr(ip), Monitored: monitored, UserName: "chefe"})
	require.NoError(t, err)
	require.NoError(t, q.SetPortalDeviceNetBoxID(ctx, store.SetPortalDeviceNetBoxIDParams{ID: d.ID, NetboxID: &netboxID}))
	return d.ID
}

func snmp(community string) config.CredentialProfile {
	return config.CredentialProfile{SNMP: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret(community)}}
}

func TestDBStoreDevicesEEstado(t *testing.T) {
	ctx, s := dbStore(t)
	a := cadastro(ctx, t, s.Pool, "192.0.2.1", true, 10)
	b := cadastro(ctx, t, s.Pool, "192.0.2.2", false, 20) // sem Monitorar
	_ = cadastro(ctx, t, s.Pool, "192.0.2.3", true, 30)   // sem SNMP
	v3 := cadastro(ctx, t, s.Pool, "192.0.2.4", true, 40)
	require.NoError(t, s.Creds.Save(ctx, a, snmp("ca"), "chefe"))
	require.NoError(t, s.Creds.Save(ctx, b, snmp("cb"), "chefe"))
	p3 := snmp("c3")
	p3.SNMP.Version = "v3"
	require.NoError(t, s.Creds.Save(ctx, v3, p3, "chefe"))

	ds, err := s.Devices(ctx)
	require.NoError(t, err)
	require.Len(t, ds, 2, "o v3 vem, e o Syncer o deixa de fora")
	assert.Equal(t, a, ds[0].ID)
	assert.Equal(t, "v3", ds[1].Version)
	assert.Equal(t, "ca", ds[0].Community.Reveal())
	assert.Equal(t, int64(1), ds[0].Revision)

	// Sem SNMP no cadastro, não há o que esperar.
	ready, err := s.DeviceAuthReady(ctx, 30)
	require.NoError(t, err)
	assert.True(t, ready)
	// SNMP v3 nunca vai ao bloco: o discover não espera.
	ready, err = s.DeviceAuthReady(ctx, 40)
	require.NoError(t, err)
	assert.True(t, ready)
	ready, err = s.DeviceAuthReady(ctx, 10)
	require.NoError(t, err)
	assert.False(t, ready, "sem entrada no arquivo")

	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	applied := []Applied{{ID: a, IP: netip.MustParseAddr("192.0.2.1"), Revision: 1, WrittenAt: t0}}
	st := State{Mode: model.Apply, Fingerprint: "fp", CheckedAt: t0, WrittenAt: t0, RestartPending: true, Changes: "entram: palantir-1"}
	require.NoError(t, s.SaveState(ctx, st, applied))
	ready, err = s.DeviceAuthReady(ctx, 10)
	require.NoError(t, err)
	assert.False(t, ready, "gravada, mas o backend não reiniciou")

	st.RestartedAt, st.RestartPending = t0.Add(time.Second), false
	require.NoError(t, s.SaveState(ctx, st, nil))
	ready, err = s.DeviceAuthReady(ctx, 10)
	require.NoError(t, err)
	assert.True(t, ready)

	got, gotApplied, err := s.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, st.Fingerprint, got.Fingerprint)
	assert.True(t, got.RestartedAt.Equal(st.RestartedAt))
	assert.Equal(t, applied[0].ID, gotApplied[0].ID)

	// Troca da community: revisão nova, a entrada não vale mais.
	require.NoError(t, s.Creds.Save(ctx, a, snmp("ca2"), "chefe"))
	ready, err = s.DeviceAuthReady(ctx, 10)
	require.NoError(t, err)
	assert.False(t, ready)
}
