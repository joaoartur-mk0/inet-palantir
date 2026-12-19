package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func syncRows() []store.ListSyncMatrixRow {
	ip := func(s string) *netip.Addr {
		a := netip.MustParseAddr(s)
		return &a
	}
	return []store.ListSyncMatrixRow{
		// Igual nos quatro.
		{RegistryID: 1, MgmtIp: netip.MustParseAddr("192.0.2.1"), RegistryName: new("SW-OK"), Monitored: true, NetboxID: new(int32(11)),
			NetboxName: new("SW-OK"), PrimaryIp: ip("192.0.2.1"), NetboxStatus: new("active"), State: new(provision.StateProvisioned),
			Librenms: new("ativo"), LibrenmsID: new(int32(101)), NetdiscoKnown: new(true), CheckedAt: ts()},
		// Falta no Netdisco.
		{RegistryID: 2, MgmtIp: netip.MustParseAddr("192.0.2.2"), RegistryName: new("SW-ND"), Monitored: true, NetboxID: new(int32(12)),
			NetboxName: new("SW-ND"), PrimaryIp: ip("192.0.2.2"), NetboxStatus: new("active"), State: new(provision.StateFailed),
			Reasons: []string{"Netdisco: discover sem resposta"}, Librenms: new("ativo"), NetdiscoKnown: new(false), NetdiscoJob: new("discover error")},
		// Ainda não criado no NetBox.
		{RegistryID: 3, MgmtIp: netip.MustParseAddr("192.0.2.3"), Monitored: true},
		// Nome editado direto no NetBox.
		{RegistryID: 4, MgmtIp: netip.MustParseAddr("192.0.2.4"), RegistryName: new("SW-CAD"), Monitored: true, NetboxID: new(int32(14)),
			NetboxName: new("SW-OUTRO"), PrimaryIp: ip("192.0.2.4"), NetboxStatus: new("active"), State: new(provision.StateProvisioned),
			Librenms: new("ativo"), NetdiscoKnown: new(true)},
		// Sem monitorar: fora das ferramentas, em dia.
		{RegistryID: 5, MgmtIp: netip.MustParseAddr("192.0.2.5"), RegistryName: new("SW-SEM"), NetboxID: new(int32(15)),
			NetboxName: new("SW-SEM"), PrimaryIp: ip("192.0.2.5"), NetboxStatus: new("active"), State: new(provision.StateUnmonitored),
			Librenms: new("ausente"), NetdiscoKnown: new(false)},
	}
}

func (fakeStore) ListSyncMatrix(context.Context, int32) ([]store.ListSyncMatrixRow, error) {
	return syncRows(), nil
}

func (fakeStore) ListInventoryOutsideRegistry(context.Context, int32) ([]store.ListInventoryOutsideRegistryRow, error) {
	return []store.ListInventoryOutsideRegistryRow{{NetboxID: 90, Name: "<b>NB-SO</b>", State: provision.StateProvisioned, UpdatedAt: ts()}}, nil
}

func TestR0_MatrizMostraCadaSistema(t *testing.T) {
	rows := syncRows()
	ok := matrixRow(rows[0])
	assert.True(t, ok.Synced)
	assert.Equal(t, "ativo (#101)", ok.LibreNMS.Text)

	nd := matrixRow(rows[1])
	assert.False(t, nd.Synced)
	assert.True(t, nd.LibreNMS.OK)
	assert.False(t, nd.Netdisco.OK)
	assert.Contains(t, nd.Netdisco.Text, "discover error")
	assert.Contains(t, nd.Netdisco.Text, "Netdisco: discover sem resposta", "o motivo da falta")

	pend := matrixRow(rows[2])
	assert.False(t, pend.NetBox.OK)
	assert.Equal(t, "DEV-192-0-2-3", pend.Label)
	assert.Equal(t, "depende do NetBox", pend.LibreNMS.Text)

	name := matrixRow(rows[3])
	assert.False(t, name.NetBox.OK)
	assert.Contains(t, name.NetBox.Text, "nome SW-OUTRO ≠ cadastro SW-CAD")

	unmon := matrixRow(rows[4])
	assert.True(t, unmon.Synced, "sem monitorar não precisa estar nas ferramentas")
}

func TestR0_MatrizRetiradoEDeviceApagado(t *testing.T) {
	r := syncRows()[0]
	r.RetiredAt = pgtype.Timestamptz{Valid: true}
	row := matrixRow(r)
	assert.False(t, row.NetBox.OK, "retirado precisa estar em decommissioning")
	r.NetboxStatus = new(provision.StatusDecommissioning)
	assert.True(t, matrixRow(r).Synced)

	r = syncRows()[0]
	r.State = new(provision.StateDeleted)
	assert.Contains(t, matrixRow(r).NetBox.Text, "recria")
	r.State = nil
	assert.Contains(t, matrixRow(r).NetBox.Text, "sem leitura")
}

func TestPaginaSincronizacao(t *testing.T) {
	e := newManageEnv(t, false)
	w := e.do(t, http.MethodGet, "/sincronizacao", "fulano", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `<a href="/sincronizacao" aria-current="page">Sincronização</a>`)
	assert.Contains(t, body, "<strong>2 de 5</strong>")
	assert.Contains(t, body, "só com diferença (3)")
	assert.Contains(t, body, "&lt;b&gt;NB-SO&lt;/b&gt;", "fora do cadastro, escapado")
	assert.Less(t, strings.Index(body, "SW-ND"), strings.Index(body, "SW-OK"), "diferenças primeiro")

	diff := e.do(t, http.MethodGet, "/sincronizacao?diferencas=1", "fulano", nil, nil).Body.String()
	assert.NotContains(t, diff, "SW-OK")
	assert.Contains(t, diff, "SW-ND")

	api := e.do(t, http.MethodGet, "/api/v1/sync-matrix", "fulano", nil, nil)
	require.Equal(t, http.StatusOK, api.Code)
	var out struct {
		Total   int `json:"total"`
		Synced  int `json:"synced"`
		Devices []struct {
			Device string `json:"device"`
			Synced bool   `json:"synced"`
		} `json:"devices"`
	}
	require.NoError(t, json.Unmarshal(api.Body.Bytes(), &out))
	assert.Equal(t, 5, out.Total)
	assert.Equal(t, 2, out.Synced)
	assert.Len(t, out.Devices, 5)
}

func (fakeStore) GetNetdiscoAuthState(context.Context) ([]store.NetdiscoAuthState, error) {
	return []store.NetdiscoAuthState{{ID: true, Mode: "apply", CheckedAt: ts(), WrittenAt: ts(), RestartedAt: ts(),
		Changes: "entram: palantir-1 (192.0.2.1)", Error: "conectar a nd:22: connection refused"}}, nil
}

func TestR0_MatrizMostraACredencialDoNetdisco(t *testing.T) {
	rows := syncRows()
	ok := rows[0]
	for state, synced := range map[string]bool{"em_dia": true, "sem_snmp": true, "snmp_v3": true, "ausente": false, "aguardando_reinicio": false, "desatualizada": false} {
		ok.DeviceAuth = state
		row := matrixRow(ok)
		require.True(t, row.Synced)
		withDeviceAuth(&row, ok)
		assert.Equal(t, synced, row.Synced, state)
		assert.Contains(t, row.Netdisco.Text, deviceAuthText[state])
	}
	// Sem monitorar: fora do Netdisco, nada a conferir.
	unmon := rows[4]
	unmon.DeviceAuth = "ausente"
	row := matrixRow(unmon)
	withDeviceAuth(&row, unmon)
	assert.NotContains(t, row.Netdisco.Text, "device_auth")
}

func TestPaginaSincronizacaoComDeviceAuth(t *testing.T) {
	e := newManageEnv(t, false)
	body := e.do(t, http.MethodGet, "/sincronizacao", "fulano", nil, nil).Body.String()
	assert.NotContains(t, body, "Credenciais no Netdisco", "desligado")

	e.deviceAuth = true
	body = e.do(t, http.MethodGet, "/sincronizacao", "fulano", nil, nil).Body.String()
	assert.Contains(t, body, "Credenciais no Netdisco")
	assert.Contains(t, body, "entram: palantir-1 (192.0.2.1)")
	assert.Contains(t, body, "connection refused")
}
