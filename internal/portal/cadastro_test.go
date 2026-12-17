package portal

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDevices struct {
	calls []string
	last  DeviceInput
}

func (f *fakeDevices) List(context.Context) ([]DeviceRow, error) {
	return []DeviceRow{
		{ID: 1, DeviceInput: DeviceInput{IP: "192.0.2.77"}, State: DeviceStatePending, UpdatedBy: "chefe"},
		{ID: 2, DeviceInput: DeviceInput{IP: "192.0.2.78", Name: "<b>SW</b>", Platform: "huawei-vrp", Site: "pop-centro", Role: "switch"},
			NetBoxID: 9, State: DeviceStateCreated, Stored: StoredCreds{SNMP: &StoredBlock{Option: "v2c"}, SSH: &StoredBlock{User: "<i>leitura</i>"}}},
		{ID: 3, DeviceInput: DeviceInput{IP: "192.0.2.79"}, State: DeviceStateRetired, RetiredBy: "chefe"},
	}, nil
}

func (f *fakeDevices) Get(ctx context.Context, id int64) (DeviceRow, error) {
	rows, _ := f.List(ctx)
	for _, r := range rows {
		if r.ID == id {
			return r, nil
		}
	}
	return DeviceRow{}, &DecisionError{Status: http.StatusNotFound, Msg: "cadastro não existe"}
}

func (f *fakeDevices) Choices(context.Context) (DeviceChoices, error) {
	return DeviceChoices{Sites: []Choice{{Slug: "pop-centro", Name: "POP-CENTRO"}}, Roles: []Choice{{Slug: "switch", Name: "Switch"}},
		Platforms: []string{"huawei-vrp", "routeros-v7"}}, nil
}

func (f *fakeDevices) Create(_ context.Context, in DeviceInput, user string) (string, error) {
	f.calls, f.last = append(f.calls, "create "+user), in
	if in.Monitored && in.Creds.SNMP == nil {
		return "", &DecisionError{Status: http.StatusBadRequest, Msg: "informe a credencial SNMP do device"}
	}
	return "device <b>DEV</b> criado", nil
}

func (f *fakeDevices) Update(_ context.Context, _ int64, in DeviceInput, user string) (string, error) {
	f.calls, f.last = append(f.calls, "update "+user), in
	return "alterado", nil
}

func (f *fakeDevices) Retire(_ context.Context, _ int64, user string) (string, error) {
	f.calls = append(f.calls, "retire "+user)
	return "retirado", nil
}

func (f *fakeDevices) Delete(_ context.Context, id int64, confirm, user string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("delete %d %s %s", id, confirm, user))
	return "excluído", nil
}

func TestCadastroListaParaTodosFormularioSoParaApprover(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodGet, "/cadastro", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `<a href="/cadastro" aria-current="page">Cadastro</a>`)
	assert.Contains(t, body, "192.0.2.77")
	assert.Contains(t, body, "&lt;b&gt;SW&lt;/b&gt;", "nome escapado")
	assert.Contains(t, body, `hx-post="/cadastro"`)
	assert.Contains(t, body, `hx-post="/cadastro/1/retirar"`)
	assert.Contains(t, body, `hx-post="/cadastro/3/excluir"`, "retirado ainda pode ser excluído")
	assert.NotContains(t, body, `hx-post="/cadastro/3/retirar"`, "retirado não tem ação")
	assert.Contains(t, body, "R7")
	assert.Contains(t, body, "SNMP v2c SSH &lt;i&gt;leitura&lt;/i&gt;", "credenciais guardadas, sem segredo e escapadas")
	assert.Contains(t, body, `name="snmp_comunidade"`)

	viewer := e.do(t, http.MethodGet, "/cadastro", "fulano", nil, nil)
	require.Equal(t, http.StatusOK, viewer.Code)
	assert.Contains(t, viewer.Body.String(), "192.0.2.77")
	assert.NotContains(t, viewer.Body.String(), `hx-post="/cadastro`)
}

func TestCadastroSoParaApproverComCSRF(t *testing.T) {
	e := newManageEnv(t, true)
	form := url.Values{"ip": {"192.0.2.10"}, "snmp": {"1"}, "snmp_comunidade": {"x"}}
	for _, p := range []string{"/cadastro", "/cadastro/1", "/cadastro/1/retirar", "/cadastro/1/excluir"} {
		assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, p, "fulano", form, e.csrf("fulano")).Code, "viewer: %s", p)
		assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodPost, p, "chefe", form, nil).Code, "sem csrf: %s", p)
	}
	assert.Equal(t, http.StatusForbidden, e.do(t, http.MethodGet, "/cadastro/1/editar", "fulano", nil, nil).Code)
	assert.Empty(t, e.devices.calls)
}

func TestCadastrarPeloPortal(t *testing.T) {
	e := newManageEnv(t, true)
	form := url.Values{"ip": {"192.0.2.10"}, "nome": {"SW-X"}, "platform": {"huawei-vrp"}, "modelo": {"S5735"}, "site": {"pop-centro"},
		"role": {"switch"}, "descricao": {"rack 2"}, "monitorar": {"1"}, "snmp": {"1"}, "snmp_opcao": {"v2c"}, "snmp_comunidade": {"comunidade-de-teste"},
		"routeros": {"1"}, "routeros_usuario": {"leitura"}, "routeros_opcao": {"rest"}, "routeros_senha": {"senha-de-teste"}}
	w := e.do(t, http.MethodPost, "/cadastro", "chefe", form, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "device &lt;b&gt;DEV&lt;/b&gt; criado", w.Body.String(), "mensagem escapada")
	assert.Equal(t, DeviceInput{IP: "192.0.2.10", Name: "SW-X", Platform: "huawei-vrp", Model: "S5735", Site: "pop-centro", Role: "switch",
		Description: "rack 2", Monitored: true, Creds: Credentials{SNMP: &BlockInput{Option: "v2c", Secret: "comunidade-de-teste"},
			RouterOS: &BlockInput{User: "leitura", Option: "rest", Secret: "senha-de-teste"}}}, e.devices.last)

	for _, v := range []string{"comunidade-de-teste", "senha-de-teste"} {
		assert.NotContains(t, w.Body.String(), v, "o segredo não volta (R10)")
		assert.NotContains(t, e.logs.String(), v, "o segredo não vai ao log (R10)")
	}

	form.Del("snmp")
	w = e.do(t, http.MethodPost, "/cadastro", "chefe", form, e.csrf("chefe"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "SNMP")
}

func TestEditarERetirarPeloPortal(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodGet, "/cadastro/2/editar", "chefe", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `hx-post="/cadastro/2"`)
	assert.Contains(t, body, `name="nome" maxlength="64" value="&lt;b&gt;SW&lt;/b&gt;" placeholder="em branco: DEV-10-0-0-1">`, "device criado: nome editável (ADR 0010)")
	assert.Contains(t, body, `<option value="pop-centro" selected>`)
	assert.NotContains(t, body, "readonly")
	assert.Contains(t, body, `placeholder="comunidade (em branco mantém)"`, "SNMP guardado: o segredo não volta à página (R10)")
	assert.Contains(t, body, `name="ssh_usuario" placeholder="usuário só de leitura" maxlength="256" value="&lt;i&gt;leitura&lt;/i&gt;"`)

	pend := e.do(t, http.MethodGet, "/cadastro/1/editar", "chefe", nil, nil).Body.String()
	assert.Contains(t, pend, `placeholder="comunidade"`, "sem SNMP guardado, a comunidade é obrigatória")

	assert.Equal(t, http.StatusNotFound, e.do(t, http.MethodGet, "/cadastro/99/editar", "chefe", nil, nil).Code)
	assert.Equal(t, http.StatusBadRequest, e.do(t, http.MethodPost, "/cadastro/x", "chefe", url.Values{}, e.csrf("chefe")).Code)

	w = e.do(t, http.MethodPost, "/cadastro/2", "chefe", url.Values{"ip": {"192.0.2.78"}, "snmp": {"1"}}, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	w = e.do(t, http.MethodPost, "/cadastro/2/retirar", "chefe", url.Values{}, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []string{"update chefe", "retire chefe"}, e.devices.calls)
}

func TestR4_ExcluirPeloPortalPedeONome(t *testing.T) {
	e := newManageEnv(t, true)
	w := e.do(t, http.MethodPost, "/cadastro/2/excluir", "chefe", url.Values{"confirmar": {"SW-X"}}, e.csrf("chefe"))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []string{"delete 2 SW-X chefe"}, e.devices.calls, "o nome digitado vai para a confirmação")
}
