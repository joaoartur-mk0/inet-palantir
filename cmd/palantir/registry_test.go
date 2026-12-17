package main

import (
	"context"
	"log/slog"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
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

func ownedRow(id int64, ip string, netboxID int32) store.PortalDevice {
	r := linkedRow(id, ip, netboxID)
	r.OwnedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	return r
}

func ownedCatalog() model.Catalog {
	return model.Catalog{
		Sites:       []model.CatalogItem{{ID: 1, Slug: "pop-sul", Name: "POP Sul"}, {ID: 2, Slug: "pop-norte", Name: "POP Norte"}},
		Roles:       []model.CatalogItem{{ID: 3, Slug: "switch", Name: "Switch"}, {ID: 4, Slug: "olt", Name: "OLT"}},
		Platforms:   []model.CatalogItem{{ID: 5, Slug: "huawei-vrp"}, {ID: 6, Slug: "routeros-v7"}},
		DeviceTypes: []model.CatalogItem{{ID: 7, Slug: "s5720-28x", Name: "S5720-28X"}, {ID: 8, Slug: "s6730", Name: "S6730"}},
		Tags:        []model.CatalogItem{{ID: 9, Slug: model.TagMonitor}, {ID: 10, Slug: model.TagImported}},
	}
}

func TestR5_CampoDoPortalDesfeito(t *testing.T) {
	r := ownedRow(1, "192.0.2.1", 7)
	r.Name, r.Site, r.Role, r.Platform = new("SW-SUL-01"), new("pop-sul"), new("switch"), new("huawei-vrp")
	r.Model, r.Description, r.Monitored = new("S5720-28X"), new("switch do POP"), true
	// Editado direto no NetBox: tudo diferente do cadastro.
	d := nbDev(7, "SW-RENOMEADO", "192.0.2.99")
	d.Site, d.Role, d.Platform, d.Model, d.Description = "POP Norte", "OLT", "routeros-v7", "S6730", "outra"
	d.Status, d.Tags = "decommissioning", []string{model.TagImported}
	nb := &model.Intended{Devices: []model.Device{d}, Catalog: ownedCatalog(), IPs: []model.IPAddr{
		{Device: "SW-RENOMEADO", Interface: "mgmt", Address: netip.MustParsePrefix("192.0.2.1/24"), NetBoxID: 77}}}
	res := &importer.Result{}

	undos, unresolved := enforceRegistry([]store.PortalDevice{r}, nb, res)
	assert.Empty(t, unresolved)
	got := map[string]model.Change{}
	for _, c := range res.Plan.Changes {
		assert.Equal(t, model.OriginPortal, c.Origin)
		assert.Equal(t, 7, c.ObjectID)
		got[c.Field] = c
	}
	assert.Equal(t, "SW-SUL-01", got[model.FieldName].To)
	assert.Equal(t, "pop-sul", got[model.FieldSite].To)
	assert.Equal(t, "switch", got[model.FieldRole].To)
	assert.Equal(t, "huawei-vrp", got[model.FieldPlatform].To)
	assert.Equal(t, "s5720-28x", got[model.FieldDeviceType].To)
	assert.Equal(t, "switch do POP", got[model.FieldDescription].To)
	assert.Equal(t, model.TagImported+","+model.TagMonitor, got[model.FieldTags].To, "monitorar volta, as outras tags ficam")
	assert.Equal(t, statusActive, got[model.FieldStatus].To, "só a retirada pelo portal põe em decommissioning")
	assert.Equal(t, "192.0.2.1/24", got[model.FieldPrimaryIP].To)
	assert.Equal(t, 77, res.Plan.Refs[model.RefKey(model.KindIP, "192.0.2.1/24")])
	assert.Equal(t, 1, res.Plan.Refs[model.RefKey(model.FieldSite, "pop-sul")])
	require.Len(t, undos, 1)
	assert.Len(t, undos[0].fields, 9)

	// Igual ao cadastro: nada muda (R3).
	same := nbDev(7, "SW-SUL-01", "192.0.2.1")
	same.Site, same.Role, same.Platform, same.Model, same.Description = "POP Sul", "Switch", "huawei-vrp", "S5720 28X", "switch do POP"
	same.Status, same.Tags = "active", []string{model.TagImported, model.TagMonitor}
	res = &importer.Result{}
	undos, _ = enforceRegistry([]store.PortalDevice{r}, &model.Intended{Devices: []model.Device{same}, Catalog: ownedCatalog()}, res)
	assert.Empty(t, undos)
	assert.Empty(t, res.Plan.Changes)
}

func TestCampoDoPortalSemValorNoNetBoxViraPendencia(t *testing.T) {
	r := ownedRow(1, "192.0.2.1", 7)
	r.Site, r.Model, r.Description = new("pop-inexistente"), new("XYZ-9000"), nil
	d := nbDev(7, "SW", "192.0.2.50")
	d.Site, d.Model, d.Description = "POP Sul", "S6730", "do NetBox"
	res := &importer.Result{}
	_, unresolved := enforceRegistry([]store.PortalDevice{r}, &model.Intended{Devices: []model.Device{d}, Catalog: ownedCatalog()}, res)
	kinds := map[string]int{}
	for _, u := range unresolved {
		kinds[u.Kind]++
	}
	assert.Equal(t, map[string]int{pendingOwnedRef: 2, pendingOwnedIP: 1}, kinds)
	assert.Empty(t, res.Plan.Changes, "descrição vazia no cadastro não é do portal; o resto não tem como voltar")
}

func TestCampoDoPortalJaNoPlanoNaoDuplica(t *testing.T) {
	r := ownedRow(1, "192.0.2.1", 7)
	r.Platform = new("huawei-vrp")
	d := nbDev(7, "SW", "192.0.2.1")
	d.Platform = "routeros-v7"
	res := &importer.Result{Plan: model.Plan{Changes: []model.Change{{Kind: model.KindDevice, Op: model.OpUpdate, Key: "SW", ObjectID: 7,
		Field: model.FieldPlatform, To: "huawei-vrp"}}}}
	undos, _ := enforceRegistry([]store.PortalDevice{r}, &model.Intended{Devices: []model.Device{d}, Catalog: ownedCatalog()}, res)
	assert.Empty(t, undos)
	assert.Len(t, res.Plan.Changes, 1, "o lote recusaria a mudança dupla")
}

func TestCadastroToma0NetBoxComoPontoDePartida(t *testing.T) {
	r := linkedRow(1, "192.0.2.1", 7) // ligado antes da 0010: sem owned_at
	r.Name, r.Site = new("NOME-ANTIGO"), new("pop-norte")
	db := &fakeDB{portal: []store.PortalDevice{r}}
	d := nbDev(7, "SW-EDITADO-NO-NETBOX", "192.0.2.1")
	d.Site, d.Role, d.Platform, d.Model, d.Description = "POP Sul", "Switch", "huawei-vrp", "S5720-28X", "desc"
	d.Tags = []string{model.TagMonitor}
	nb := &model.Intended{Devices: []model.Device{d}, Catalog: ownedCatalog()}

	got, err := syncRegistry(t.Context(), db, nb, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Equal(t, 1, got.baselined)
	row := db.portal[0]
	assert.Equal(t, "SW-EDITADO-NO-NETBOX", *row.Name, "a edição feita quando o NetBox era a fonte não é desfeita")
	assert.Equal(t, "pop-sul", *row.Site, "o cadastro guarda o slug")
	assert.Equal(t, "switch", *row.Role)
	assert.True(t, row.Monitored)
	require.Len(t, got.owned, 1)

	res := &importer.Result{}
	undos, unresolved := enforceRegistry(got.owned, nb, res)
	assert.Empty(t, undos)
	assert.Empty(t, unresolved)

	// Da segunda vez em diante, o cadastro decide.
	got, err = syncRegistry(t.Context(), db, nb, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Zero(t, got.baselined)
}

func TestR2_CampoDoPortalEmDryRunNaoRegistraJournal(t *testing.T) {
	calls := 0
	journal := func(context.Context, int, string, string, model.Mode) error { calls++; return nil }
	undos := []undo{{registryID: 1, netboxID: 7, device: "SW", fields: []string{model.FieldName, model.FieldSite}}}
	// Nada gravado (dry-run ou falha): sem journal.
	journalUndos(t.Context(), undos, model.ApplyResult{Mode: model.DryRun}, journal, slog.New(slog.DiscardHandler))
	assert.Zero(t, calls)
	applied := model.ApplyResult{Mode: model.Apply, Applied: []model.Change{{Kind: model.KindDevice, ObjectID: 7, Field: model.FieldName,
		Origin: model.OriginPortal, Reason: reasonUndo}}}
	journalUndos(t.Context(), undos, applied, journal, slog.New(slog.DiscardHandler))
	assert.Equal(t, 1, calls)
}

// TestR5_CicloParcialUsaOsCamposDoPortal: o ciclo --device não adota nem
// desliga nada, mas entrega ao plano os cadastros com os campos do portal
// valendo, só os do escopo (R5, ADR 0010).
func TestR5_CicloParcialUsaOsCamposDoPortal(t *testing.T) {
	owned := linkedRow(10, "192.0.2.1", 1)
	owned.OwnedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	outside := linkedRow(11, "192.0.2.2", 2)
	outside.OwnedAt = owned.OwnedAt
	db := &fakeDB{portal: []store.PortalDevice{owned, outside, linkedRow(12, "192.0.2.3", 3)}}
	nb := &model.Intended{Devices: []model.Device{nbDev(1, "SW-NO-ESCOPO", "192.0.2.1"), nbDev(3, "SW-SEM-BASELINE", "192.0.2.3")}}

	got, err := ownedRegistry(t.Context(), db, nb)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(10), got[0].ID)
	assert.Len(t, db.portal, 3, "o ciclo parcial não adota nada")
	assert.NotNil(t, db.portal[1].NetboxID, "nem desliga o que está fora do escopo")
}
