package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/fakes"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// ambienteCollect sobe os fakes com os fixtures e um NetBox falso que serve
// testdata/netbox, e escreve config.yaml e secrets.yaml apontando para eles.
// Qualquer gravação nos fakes falha o teste: collect só lê (o login do
// Netdisco, que não grava nada, é a exceção).
func ambienteCollect(t *testing.T) (cfgPath, secPath string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	fixtures := os.DirFS("../../testdata")
	guard := func(h http.Handler, allowLogin bool) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// No Netdisco, POST /login só obtém a chave (netdisco.auth: login).
			if r.Method != http.MethodGet && (!allowLogin || r.URL.Path != "/login") {
				t.Errorf("collect gravou: %s %s", r.Method, r.URL.Path)
			}
			h.ServeHTTP(w, r)
		})
	}
	somenteLeitura := func(h http.Handler) http.Handler { return guard(h, false) }
	nd := httptest.NewServer(guard(fakes.NewNetdisco(fixtures), true))
	ln := httptest.NewServer(somenteLeitura(fakes.NewLibreNMS(fixtures)))
	files := map[string]string{
		"/api/status/": "status.json", "/api/dcim/devices/": "devices.json", "/api/dcim/interfaces/": "interfaces.json",
		"/api/dcim/cables/": "cables.json", "/api/ipam/ip-addresses/": "ip-addresses.json", "/api/ipam/vlans/": "vlans.json", "/api/ipam/vlan-groups/": "vlan-groups.json",
	}
	nb := httptest.NewServer(somenteLeitura(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(filepath.Join("../../testdata/netbox", files[r.URL.Path]))
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	})))
	t.Cleanup(func() { nd.Close(); ln.Close(); nb.Close() })

	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	secPath = filepath.Join(dir, "secrets.yaml")
	cfg := "env: local\ndatabase_url: \"postgres://palantir@localhost/palantir\"\n" +
		"netbox: { url: \"" + nb.URL + "\", service_username: palantir }\n" +
		"netdisco: { url: \"" + nd.URL + "\" }\nlibrenms: { url: \"" + ln.URL + "\" }\n"
	sec := "netbox_token: \"nbt_x.y\"\nnetbox_webhook_secret: \"x\"\nnetdisco_token: \"x\"\nlibrenms_token: \"x\"\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))
	require.NoError(t, os.WriteFile(secPath, []byte(sec), 0o600))
	return cfgPath, secPath
}

func TestCollectTodasAsFontesSaidaEstavel(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, first, errOut := runArgs(t, "collect", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	_, second, _ := runArgs(t, "collect", "--config", cfg, "--secrets", sec)
	assert.Equal(t, first, second, "duas coletas iguais, mesma saída")

	assert.Contains(t, first, "Fontes: librenms (3 devices), netdisco (3 devices)")
	assert.Contains(t, first, "huawei-vrp")
	assert.Contains(t, first, "datacom-dmos")
	assert.Contains(t, first, "Divergências:")
	assert.Contains(t, first, "vizinho")
	assert.Contains(t, first, "Falhas: 0")
}

func TestCollectJSONMesclado(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, out, errOut := runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--format", "json")
	require.Equal(t, 0, code, errOut)
	var v model.View
	require.NoError(t, json.Unmarshal([]byte(out), &v))
	assert.Len(t, v.Sources, 2)
	assert.Len(t, v.Devices, 5, "o Huawei visto pelas duas fontes vira um só")
}

func TestCollectUmaFonteEUmDevice(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, out, errOut := runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--source", "librenms", "--format", "json")
	require.Equal(t, 0, code, errOut)
	var o model.Observation
	require.NoError(t, json.Unmarshal([]byte(out), &o))
	require.Len(t, o.Devices, 3)

	name := o.Devices[0].Name
	code, out, errOut = runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--source", "librenms", "--device", strings.ToUpper(name))
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "librenms (1 devices)")
}

func TestCollectNetBox(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, out, errOut := runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--source", "netbox")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "NetBox: 4 devices")
	assert.Contains(t, out, "SW-CENTRO-01 GigabitEthernet0/0/1 <-> RB-CENTRO-01 sfp-sfpplus1 (lldp)")

	code, out, _ = runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--source", "netbox", "--device", "RB-CENTRO-01")
	require.Equal(t, 0, code)
	assert.Contains(t, out, "NetBox: 1 devices")
}

func TestCollectFonteForaSaiComErroMasImprime(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	raw, err := os.ReadFile(cfg)
	require.NoError(t, err)
	broken := strings.Replace(string(raw), "librenms: { url: \"http://127.0.0.1", "librenms: { url: \"http://127.0.0.1:1#", 1)
	require.NoError(t, os.WriteFile(cfg, []byte(broken), 0o600))

	code, js, _ := runArgs(t, "collect", "--config", cfg, "--secrets", sec, "--format", "json")
	assert.Equal(t, 1, code)
	var v model.View
	require.NoError(t, json.Unmarshal([]byte(js), &v))
	require.Len(t, v.Unavailable, 1, "o JSON diz qual fonte faltou")
	assert.Equal(t, model.OriginLibreNMS, v.Unavailable[0].Source)

	code, out, errOut := runArgs(t, "collect", "--config", cfg, "--secrets", sec)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "Fontes: netdisco (3 devices)")
	assert.Contains(t, out, "Fonte indisponível: librenms")
	assert.Contains(t, errOut, "fonte indisponível")
}

func TestCollectRecusaOpcaoInvalida(t *testing.T) {
	code, _, errOut := runArgs(t, "collect", "--source", "routeros")
	assert.Equal(t, 2, code, "uso incorreto")
	assert.Contains(t, errOut, "--source")
	code, _, errOut = runArgs(t, "collect", "--format", "xml")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--format")
}

func TestCollectTimeoutInvalidoEErroDeUso(t *testing.T) {
	code, _, errOut := runArgs(t, "collect", "--timeout", "0s")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--timeout")
}
