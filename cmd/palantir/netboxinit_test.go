package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tokenAdmin = "nbt_admin.sentinela-do-admin"

// fakeNetBoxBase guarda o que é criado e devolve nas listas, como o NetBox.
type fakeNetBoxBase struct {
	t      *testing.T
	mu     sync.Mutex
	objs   map[string][]map[string]any
	posts  []string
	auths  map[string]string // método -> último Authorization
	nextID int
}

func (f *fakeNetBoxBase) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auths[r.Method] = r.Header.Get("Authorization")
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		list := f.objs[r.URL.Path]
		_ = json.NewEncoder(w).Encode(map[string]any{"count": len(list), "results": list})
	case http.MethodPost:
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		require.NoError(f.t, json.Unmarshal(raw, &body))
		f.nextID++
		obj := map[string]any{"id": f.nextID, "name": body["name"], "slug": body["slug"]}
		// Devolve nas listas o que o NetBox devolveria: referências como objeto.
		byID := func(path string, id any) map[string]any {
			for _, o := range f.objs[path] {
				if n, ok := id.(float64); ok && o["id"] == int(n) {
					return o
				}
			}
			return nil
		}
		switch r.URL.Path {
		case "/api/extras/custom-fields/":
			obj["type"] = map[string]any{"value": body["type"]}
			obj["object_types"] = body["object_types"]
			obj["default"] = body["default"]
			if cs := byID("/api/extras/custom-field-choice-sets/", body["choice_set"]); cs != nil {
				obj["choice_set"] = map[string]any{"id": cs["id"], "name": cs["name"]}
			}
		case "/api/extras/custom-field-choice-sets/":
			obj["extra_choices"] = body["extra_choices"]
		case "/api/dcim/platforms/":
			if m := byID("/api/dcim/manufacturers/", body["manufacturer"]); m != nil {
				obj["manufacturer"] = map[string]any{"id": m["id"], "name": m["name"], "slug": m["slug"]}
			}
		}
		f.objs[r.URL.Path] = append(f.objs[r.URL.Path], obj)
		f.posts = append(f.posts, r.URL.Path)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(obj)
	default:
		f.t.Errorf("netbox-init usou %s %s: só cria (R4)", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func ambienteNetboxInit(t *testing.T) (*fakeNetBoxBase, []string) {
	t.Helper()
	f := &fakeNetBoxBase{t: t, auths: map[string]string{}, objs: map[string][]map[string]any{
		"/api/dcim/sites/": {{"id": 1, "name": "POP-CENTRO", "slug": "pop-centro"}},
	}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg, sec := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "secrets.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("env: lab\ndatabase_url: \"postgres://palantir@localhost/palantir\"\n"+
		"netbox: { url: \""+srv.URL+"\", service_username: palantir }\nnetdisco: { url: \"http://nd\" }\nlibrenms: { url: \"http://ln\" }\n"+
		"import:\n  sites:\n    - { site: pop-centro, name: CENTRO }\n    - { site: pop-inet, name: INET }\n"+
		"  roles:\n    - { role: roteador, name: \"^NE8K\" }\n    - { role: sw, platforms: [huawei-vrp] }\n"), 0o600))
	require.NoError(t, os.WriteFile(sec, []byte("netbox_token: \"nbt_servico.x\"\nnetbox_webhook_secret: \"w\"\nnetdisco_token: \"nd\"\nlibrenms_token: \"ln\"\n"), 0o600))
	return f, []string{"netbox-init", "--config", cfg, "--secrets", sec}
}

func TestR2_NetboxInitDryRunNaoGrava(t *testing.T) {
	f, args := ambienteNetboxInit(t)
	withSetupInput(t, "", false)
	// Sem o token de administrador, nem a simulação roda.
	code, _, errOut := runArgs(t, args...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, adminTokenEnv)
	assert.Empty(t, f.auths, "nada é lido com o token de serviço")

	t.Setenv(adminTokenEnv, tokenAdmin)
	code, out, errOut := runArgs(t, args...)
	require.Equal(t, 0, code, errOut)
	assert.Empty(t, f.posts)
	assert.Contains(t, out, "A criar:")
	assert.Contains(t, out, "custom_field librenms_id")
	assert.Contains(t, out, "role roteador")
	assert.Contains(t, out, `"pop-inet" (import.sites[1])`)
	assert.NotContains(t, out, `"pop-centro"`)
	assert.Contains(t, out, "Dry-run: nada foi gravado")
	assert.Equal(t, "Bearer "+tokenAdmin, f.auths[http.MethodGet], "a simulação também lê com o token de administrador")
}

func TestR10_NetboxInitTokenAdminNuncaGravadoNemImpresso(t *testing.T) {
	f, args := ambienteNetboxInit(t)
	withSetupInput(t, "", false)
	code, _, errOut := runArgs(t, append(args, "--apply")...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, adminTokenEnv)
	assert.Empty(t, f.posts)

	t.Setenv(adminTokenEnv, tokenAdmin)
	code, out, errOut := runArgs(t, append(args, "--apply")...)
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "Bearer "+tokenAdmin, f.auths[http.MethodPost])
	assert.NotContains(t, out+errOut, "sentinela-do-admin")
	raw, err := os.ReadFile(args[4])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "sentinela-do-admin", "nunca vai para o secrets.yaml")
}

func TestR3_NetboxInitIdempotente(t *testing.T) {
	f, args := ambienteNetboxInit(t)
	withSetupInput(t, "", false)
	t.Setenv(adminTokenEnv, tokenAdmin)
	code, out, errOut := runArgs(t, append(args, "--apply")...)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "Criados:")
	first := len(f.posts)
	assert.Equal(t, 2+7+3+4+6+5, first)
	assert.NotContains(t, strings.Join(f.posts, ","), "/api/dcim/sites/", "site nunca é criado")

	code, out, errOut = runArgs(t, append(args, "--apply")...)
	require.Equal(t, 0, code, errOut)
	assert.Len(t, f.posts, first, "segunda execução não cria nada")
	assert.Contains(t, out, "Nada a criar")
}

func TestNetboxInitFalhaSaiComCodigo1(t *testing.T) {
	_, args := ambienteNetboxInit(t)
	recusa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"count":0,"results":[]}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail":"You do not have permission to perform this action."}`))
	}))
	t.Cleanup(recusa.Close)
	raw, err := os.ReadFile(args[2])
	require.NoError(t, err)
	i := strings.Index(string(raw), "http://127.0.0.1")
	j := strings.Index(string(raw[i:]), "\"")
	require.NoError(t, os.WriteFile(args[2], []byte(string(raw[:i])+recusa.URL+string(raw[i+j:])), 0o600))

	withSetupInput(t, "", false)
	t.Setenv(adminTokenEnv, tokenAdmin)
	code, out, errOut := runArgs(t, append(args, "--apply")...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "não foram criados")
	assert.Contains(t, out, "manufacturer huawei: netbox: POST /api/dcim/manufacturers/: HTTP 403: You do not have permission")
	assert.Contains(t, out, "platform huawei-vrp: depende de manufacturer huawei")

	code, _, _ = runArgs(t, append(args, "--timeout", "0s")...)
	assert.Equal(t, 2, code)
}

func TestNetboxInitTokenAdminNoTerminal(t *testing.T) {
	f, args := ambienteNetboxInit(t)
	// No terminal, pede sem eco com e sem --apply.
	withSetupInput(t, "", true)
	prev := setupIO.noEchoFn
	asked := 0
	setupIO.noEchoFn = func(string, io.Writer) (string, error) { asked++; return "nbt_tty.segredo", nil }
	t.Cleanup(func() { setupIO.noEchoFn = prev })
	code, _, errOut := runArgs(t, args...)
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, 1, asked, "a simulação também pede")
	assert.Equal(t, "Bearer nbt_tty.segredo", f.auths[http.MethodGet])
	assert.Empty(t, f.posts)

	code, _, errOut = runArgs(t, append(args, "--apply")...)
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, 2, asked)
	assert.Equal(t, "Bearer nbt_tty.segredo", f.auths[http.MethodPost])

	setupIO.noEchoFn = func(string, io.Writer) (string, error) { return "  ", nil }
	code, _, errOut = runArgs(t, append(args, "--apply")...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "token de administrador vazio")
}

func TestR4_NetboxInitSoCriaEDivergenciaSaiComCodigo1(t *testing.T) {
	f, args := ambienteNetboxInit(t)
	// Custom field existente com o padrão errado: apontado, nunca alterado.
	f.objs["/api/extras/custom-fields/"] = []map[string]any{{"id": 50, "name": "palantir_collect",
		"type": map[string]any{"value": "select"}, "object_types": []string{"dcim.device"}, "default": "ssh",
		"choice_set": map[string]any{"id": 1, "name": "palantir_collect"}}}
	withSetupInput(t, "", false)
	t.Setenv(adminTokenEnv, tokenAdmin)
	code, out, errOut := runArgs(t, append(args, "--apply")...)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "diferentes do esperado")
	assert.Contains(t, out, "custom field palantir_collect: padrão ssh, esperado off")
	// Os outros seis custom fields são criados; o existente não é tocado. O
	// fake falha o teste em qualquer PATCH, PUT ou DELETE (R4).
	assert.Equal(t, 6, strings.Count(strings.Join(f.posts, ","), "/api/extras/custom-fields/"))
}
