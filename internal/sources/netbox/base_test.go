package netbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Respostas no formato do NetBox 4.7.4 (docs/apis/netbox/openapi.json),
// com os campos que BaseState lê.
var baseLists = map[string]string{
	"/api/dcim/sites/":         `{"count":1,"results":[{"id":1,"name":"POP-CENTRO","slug":"pop-centro"}]}`,
	"/api/dcim/device-roles/":  `{"count":1,"results":[{"id":2,"name":"SW","slug":"sw"}]}`,
	"/api/dcim/manufacturers/": `{"count":1,"results":[{"id":3,"name":"Huawei","slug":"huawei"}]}`,
	"/api/dcim/platforms/": `{"count":2,"results":[
		{"id":4,"name":"huawei-vrp","slug":"huawei-vrp","manufacturer":{"id":3,"name":"Huawei","slug":"huawei"}},
		{"id":5,"name":"routeros-v7","slug":"routeros-v7","manufacturer":null}]}`,
	"/api/extras/tags/": `{"count":1,"results":[{"id":6,"name":"monitorar","slug":"monitorar","color":"4caf50"}]}`,
	"/api/extras/custom-fields/": `{"count":2,"results":[
		{"id":7,"name":"palantir_collect","type":{"value":"select","label":"Selection"},"object_types":["dcim.device"],
		 "default":"off","choice_set":{"id":8,"name":"palantir_collect"}},
		{"id":9,"name":"librenms_id","type":{"value":"integer","label":"Integer"},"object_types":["dcim.device"],"default":null}]}`,
	"/api/extras/custom-field-choice-sets/": `{"count":1,"results":[
		{"id":8,"name":"palantir_collect","extra_choices":[["off","off"],["api","API"],[1,"número"]],"base_choices":null}]}`,
}

func TestBaseStateLeOCadastro(t *testing.T) {
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/dcim/device-types/" {
			t.Error("netbox-init não lê device types")
		}
		body, ok := baseLists[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	st, err := s.BaseState(context.Background())
	require.NoError(t, err)

	assert.Equal(t, BaseItem{ID: 1, Name: "POP-CENTRO"}, st.Sites["pop-centro"])
	assert.Equal(t, BaseItem{ID: 4, Name: "huawei-vrp", Parent: "huawei"}, st.Platforms["huawei-vrp"])
	assert.Empty(t, st.Platforms["routeros-v7"].Parent, "platform sem fabricante")
	assert.Equal(t, 3, st.Manufacturers["huawei"].ID)
	assert.Equal(t, 6, st.Tags["monitorar"].ID)
	assert.Equal(t, CustomFieldState{Type: "select", ObjectTypes: []string{"dcim.device"}, ChoiceSet: "palantir_collect", Default: "off"},
		st.CustomFields["palantir_collect"])
	assert.Nil(t, st.CustomFields["librenms_id"].Default)
	assert.Equal(t, ChoiceSetState{ID: 8, Choices: []string{"off", "api"}}, st.ChoiceSets["palantir_collect"],
		"só os valores em texto")
}

func TestR2_CreateBaseDryRunNaoEnvia(t *testing.T) {
	var posts []string
	var bodies []map[string]any
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("CreateBase usou %s (R4: só cria)", r.Method)
		}
		posts = append(posts, r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":42}`)
	}))
	ctx := context.Background()
	id, err := s.CreateBase(ctx, model.DryRun, BaseRole, map[string]any{"name": "SW", "slug": "sw"})
	require.NoError(t, err)
	assert.Zero(t, id)
	assert.Empty(t, posts, "dry-run não envia nada")

	for kind, path := range map[string]string{
		BaseChoiceSet: "/api/extras/custom-field-choice-sets/", BaseCustomField: "/api/extras/custom-fields/",
		BaseTag: "/api/extras/tags/", BaseManufacturer: "/api/dcim/manufacturers/",
		BasePlatform: "/api/dcim/platforms/", BaseRole: "/api/dcim/device-roles/",
	} {
		posts = nil
		id, err = s.CreateBase(ctx, model.Apply, kind, map[string]any{"name": "x"})
		require.NoError(t, err, kind)
		assert.Equal(t, 42, id)
		assert.Equal(t, []string{path}, posts, kind)
	}
	assert.Equal(t, "x", bodies[len(bodies)-1]["name"])

	_, err = s.CreateBase(ctx, model.Apply, "site", map[string]any{})
	require.ErrorIs(t, err, ErrInvalidChange, "site nunca é criado")
	_, err = s.CreateBase(ctx, model.Mode("x"), BaseRole, map[string]any{})
	require.ErrorContains(t, err, "criar role")
}

func TestCreateBaseRecusaDoNetBox(t *testing.T) {
	s := newStore(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"name":["role with this name already exists."]}`)
	}))
	_, err := s.CreateBase(context.Background(), model.Apply, BaseRole, map[string]any{"name": "SW", "slug": "sw"})
	require.ErrorContains(t, err, "POST /api/dcim/device-roles/: HTTP 400: name: role with this name already exists.")
}
