package portal

import (
	"context"
	"net/http"
	"net/netip"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func inventoryRows() []store.DeviceInventory {
	ip := netip.MustParseAddr("10.20.0.2")
	id := int32(31)
	return []store.DeviceInventory{
		{NetboxID: 7, Name: "OLT-<b>NORTE</b>", PrimaryIp: &ip, Platform: "zte-olt", NetboxStatus: "active", Monitored: true,
			State: provision.StateFailed, Reasons: []string{"librenms: 500 erro interno"}, Librenms: "ausente", Mode: "apply",
			Attempts: 2, NextAttemptAt: ts(), StateSince: ts()},
		{NetboxID: 8, Name: "SW-CENTRO-01", PrimaryIp: &ip, Platform: "huawei-vrp", NetboxStatus: "active", Monitored: true,
			State: provision.StateProvisioned, Librenms: "ativo", LibrenmsID: &id, NetdiscoKnown: true, Mode: "apply", StateSince: ts()},
		{NetboxID: 9, Name: "RB-SEM-MONITORAR", Platform: "routeros", NetboxStatus: "active",
			State: provision.StateUnmonitored, Reasons: []string{"sem a tag monitorar"}, Librenms: "ausente", Mode: "apply", StateSince: ts()},
	}
}

func (fakeStore) ListDeviceInventory(_ context.Context, arg store.ListDeviceInventoryParams) ([]store.DeviceInventory, error) {
	state := arg.State
	var out []store.DeviceInventory
	for _, r := range inventoryRows() {
		if state == nil || r.State == *state {
			out = append(out, r)
		}
	}
	return out, nil
}

func (fakeStore) CountDeviceInventory(context.Context) ([]store.CountDeviceInventoryRow, error) {
	return []store.CountDeviceInventoryRow{{State: provision.StateFailed, N: 1}, {State: provision.StateProvisioned, N: 1}, {State: provision.StateUnmonitored, N: 1}}, nil
}

func (fakeStore) GetDeviceInventory(_ context.Context, id int32) (store.DeviceInventory, error) {
	for _, r := range inventoryRows() {
		if r.NetboxID == id {
			return r, nil
		}
	}
	return store.DeviceInventory{}, pgx.ErrNoRows
}

func TestPaginaProvisionamento(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/provisionamento")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "OLT-&lt;b&gt;NORTE&lt;/b&gt;", "nome escapado")
	assert.Contains(t, body, "librenms: 500 erro interno")
	assert.Contains(t, body, "todos (3)")
	assert.Contains(t, body, "falhou (1)")
	assert.Contains(t, body, `<span class="selo erro">falhou</span>`)
	assert.Contains(t, body, `href="/provisionamento"`, "link na navegação")
	assert.NotContains(t, body, "Tentar agora", "sem gerência não há botão")

	code, body = get(t, r, "/provisionamento?estado=provisionado")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "SW-CENTRO-01")
	assert.NotContains(t, body, "RB-SEM-MONITORAR")

	code, body = get(t, r, "/provisionamento?estado=qualquer")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "RB-SEM-MONITORAR", "filtro desconhecido mostra todos")
}

func TestAPIProvisioning(t *testing.T) {
	r := portalRouter(t, false)
	code, body := get(t, r, "/api/v1/provisioning?state=falhou")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"netbox_id":7`)
	assert.Contains(t, body, `"primary_ip":"10.20.0.2"`)
	assert.Contains(t, body, `"next_attempt_at":"2026-11-30T12:00:00Z"`)
	assert.NotContains(t, body, "SW-CENTRO-01")
}

func TestTentarAgoraSoParaApproverComCSRF(t *testing.T) {
	e := newManageEnv(t, true)
	viewer := e.do(t, http.MethodGet, "/provisionamento", "fulano", nil, nil).Body.String()
	assert.NotContains(t, viewer, "Tentar agora")
	page := e.do(t, http.MethodGet, "/provisionamento", "chefe", nil, nil).Body.String()
	assert.Contains(t, page, `hx-post="/provisionamento/7/tentar"`)
	assert.NotContains(t, page, `/provisionamento/9/tentar`, "sem monitorar: a mudança é no NetBox")

	for _, p := range []string{"/provisionamento/7/tentar", "/api/v1/provisioning/7/retry"} {
		assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, p, "fulano", nil, e.csrf("fulano")).Code, "viewer: %s", p)
		assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, p, "chefe", nil, nil).Code, "sem csrf: %s", p)
	}
	assert.Empty(t, e.enqueued)
}

func TestTentarAgora(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodPost, "/provisionamento/7/tentar", "chefe", nil, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "provisionamento de OLT-&lt;b&gt;NORTE&lt;/b&gt; pedido")

	w = e.do(t, http.MethodPost, "/api/v1/provisioning/7/retry", "chefe", nil, map[string]string{"Content-Type": "application/json"})
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "já há um provisionamento")

	assert.Equal(t, http.StatusConflict, e.do(t, http.MethodPost, "/provisionamento/9/tentar", "chefe", nil, e.csrf("chefe")).Code)
	assert.Equal(t, http.StatusNotFound, e.do(t, http.MethodPost, "/provisionamento/99/tentar", "chefe", nil, e.csrf("chefe")).Code)
	assert.Equal(t, http.StatusBadRequest, e.do(t, http.MethodPost, "/provisionamento/x/tentar", "chefe", nil, e.csrf("chefe")).Code)
	assert.Equal(t, []int{7, 7}, e.enqueued)
}
