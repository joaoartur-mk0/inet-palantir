package main

import (
	"log/slog"
	"net/netip"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func nbDev(id int, name, ip string) model.Device {
	d := model.Device{Name: name, Status: "active", IDs: model.ExternalIDs{NetBox: id}}
	if ip != "" {
		d.MgmtIP = netip.MustParseAddr(ip)
	}
	return d
}

func linkedRow(id int64, ip string, netboxID int32) store.PortalDevice {
	return store.PortalDevice{ID: id, MgmtIp: netip.MustParseAddr(ip), NetboxID: &netboxID, Origin: originPortal}
}

func rowByIP(db *fakeDB, ip string) (store.PortalDevice, bool) {
	i := slices.IndexFunc(db.portal, func(r store.PortalDevice) bool { return r.MgmtIp.String() == ip })
	if i < 0 {
		return store.PortalDevice{}, false
	}
	return db.portal[i], true
}

func TestR0_CadastroAdotaODoNetBoxERecriaOApagadoForaDoPortal(t *testing.T) {
	adopt := nbDev(1, "SW-ADOTADO", "192.0.2.1")
	adopt.Platform, adopt.Site, adopt.Role = "huawei-vrp", "pop-centro", "switch"
	adopt.Tags = []string{model.TagMonitor}
	adopt.CredentialProfile = "padrao-huawei"
	leaving := nbDev(3, "SW-SAINDO", "192.0.2.3")
	leaving.Status = "decommissioning"
	nb := &model.Intended{Devices: []model.Device{adopt, nbDev(2, "SW-SEM-IP", ""), leaving, nbDev(4, "SW-DECLARADO", "192.0.2.4"), nbDev(5, "SW-OK", "192.0.2.5")}}
	db := &fakeDB{portal: []store.PortalDevice{
		linkedRow(10, "192.0.2.9", 9),                                            // sumiu do NetBox fora do portal
		{ID: 11, MgmtIp: netip.MustParseAddr("192.0.2.4"), Origin: originPortal}, // declarado, já criado por outro caminho
		linkedRow(12, "192.0.2.5", 5),
	}}

	got, err := syncRegistry(t.Context(), db, nb, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Equal(t, 2, got.adopted)
	assert.Equal(t, 1, got.linked)
	assert.Equal(t, 1, got.unlinked)

	r, ok := rowByIP(db, "192.0.2.1")
	require.True(t, ok, "o device só do NetBox entra no cadastro")
	assert.Equal(t, originNetBox, r.Origin)
	assert.Equal(t, int32(1), *r.NetboxID)
	assert.True(t, r.Monitored, "Monitorar pela tag monitorar")
	assert.Equal(t, "padrao-huawei", *r.CredentialProfile, "o perfil vai para a cópia única das credenciais")
	r, _ = rowByIP(db, "192.0.2.3")
	assert.True(t, r.RetiredAt.Valid, "em decommissioning, entra saindo")

	r, _ = rowByIP(db, "192.0.2.4")
	assert.Equal(t, int32(4), *r.NetboxID, "o declarado é ligado ao device que já existe")
	r, _ = rowByIP(db, "192.0.2.9")
	assert.Nil(t, r.NetboxID, "o apagado fora do portal volta a ser declarado e o ciclo o recria")
	r, _ = rowByIP(db, "192.0.2.5")
	assert.Equal(t, int32(5), *r.NetboxID)

	require.Len(t, got.unresolved, 1)
	assert.Equal(t, pendingAdoptNoIP, got.unresolved[0].Kind, "sem IP primário não entra sozinho, nem some (R9)")

	// Idempotente (R3): rodar de novo não adota nem desliga nada.
	got, err = syncRegistry(t.Context(), db, nb, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Zero(t, got.adopted+got.linked)
	assert.Equal(t, 0, got.unlinked)
}

func TestCadastroNaoDesligaTudoComLeituraSuspeita(t *testing.T) {
	db := &fakeDB{}
	for i := range 6 {
		db.portal = append(db.portal, linkedRow(int64(i+1), netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}).String(), int32(i+1)))
	}
	got, err := syncRegistry(t.Context(), db, &model.Intended{}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Zero(t, got.unlinked, "NetBox vazio de repente: nada é recriado")
	for _, r := range db.portal {
		assert.NotNil(t, r.NetboxID)
	}
}

func TestCadastroComIPDeOutroDeviceViraPendencia(t *testing.T) {
	db := &fakeDB{portal: []store.PortalDevice{linkedRow(1, "192.0.2.1", 1)}}
	nb := &model.Intended{Devices: []model.Device{nbDev(1, "SW-A", "192.0.2.1"), nbDev(2, "SW-B", "192.0.2.1")}}
	got, err := syncRegistry(t.Context(), db, nb, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Zero(t, got.adopted)
	require.Len(t, got.unresolved, 1)
	assert.Equal(t, pendingAdoptConflict, got.unresolved[0].Kind)
}
