package netboxinit

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
)

func vazio() *netbox.BaseState {
	return &netbox.BaseState{
		CustomFields: map[string]netbox.CustomFieldState{}, ChoiceSets: map[string]netbox.ChoiceSetState{}, Tags: map[string]netbox.BaseItem{},
		Manufacturers: map[string]netbox.BaseItem{}, Platforms: map[string]netbox.BaseItem{}, Roles: map[string]netbox.BaseItem{}, Sites: map[string]netbox.BaseItem{},
	}
}

func keys(p Plan) []string {
	var out []string
	for _, a := range p.Create {
		out = append(out, a.Kind+" "+a.Key)
	}
	return out
}

func TestBuildNetBoxVazio(t *testing.T) {
	imp := config.Import{
		Roles: []config.RoleRule{{Role: "sw"}, {Role: "roteador"}, {Role: " roteador "}},
		Sites: []config.SiteRule{{Site: "pop-inet"}, {Site: "pop-inet"}, {Site: "pop-centro"}},
	}
	st := vazio()
	st.Sites["pop-centro"] = netbox.BaseItem{ID: 1, Name: "POP-CENTRO"}
	p := Build(st, imp)
	k := keys(p)
	assert.Len(t, k, 2+7+3+4+6+5)
	assert.Equal(t, "choice_set palantir_collect", k[0], "referenciados primeiro")
	assert.Contains(t, k, "role roteador", "role citada em import.roles")
	assert.Equal(t, 1, strings.Count(strings.Join(k, ","), "role roteador"))
	assert.Equal(t, []string{`"pop-inet" (import.sites[0])`}, p.MissingSites, "site só é listado, nunca criado")
	for _, a := range p.Create {
		assert.NotEqual(t, "site", a.Kind)
	}
	for _, a := range p.Create {
		if a.Kind == netbox.BaseRole && a.Key == "roteador" {
			assert.Equal(t, "ROTEADOR", a.Body["name"])
		}
		if a.Kind == netbox.BasePlatform && a.Key == model.PlatformHuaweiVRP {
			require.NotNil(t, a.Ref)
			assert.Equal(t, Ref{Field: "manufacturer", Kind: netbox.BaseManufacturer, Key: "huawei"}, *a.Ref)
		}
	}
}

func TestR3_BuildNaoRecriaEApontaDivergencia(t *testing.T) {
	st := vazio()
	for _, c := range choiceSets {
		st.ChoiceSets[c.name] = netbox.ChoiceSetState{ID: 1, Choices: c.choices}
	}
	st.ChoiceSets["link_source"] = netbox.ChoiceSetState{ID: 2, Choices: []string{"lldp", "cdp"}}
	for _, f := range customFields {
		st.CustomFields[f.name] = netbox.CustomFieldState{Type: f.typ, ObjectTypes: []string{f.objectType}, ChoiceSet: f.choiceSet, Default: f.def}
	}
	st.CustomFields["firmware_version"] = netbox.CustomFieldState{Type: "longtext", ObjectTypes: []string{"dcim.module"}}
	for _, tg := range model.BaseTags() {
		st.Tags[tg.Slug] = netbox.BaseItem{ID: 1, Name: tg.Name}
	}
	for _, slug := range model.KnownPlatforms() {
		v, _ := model.PlatformVendor(slug)
		st.Platforms[slug] = netbox.BaseItem{ID: 1, Name: slug, Parent: v.Slug}
		st.Manufacturers[v.Slug] = netbox.BaseItem{ID: 1, Name: v.Name}
	}
	st.Platforms[model.PlatformZTETitan] = netbox.BaseItem{ID: 1, Name: "zte-titan", Parent: "huawei"}
	for _, r := range defaultRoles {
		st.Roles[r.slug] = netbox.BaseItem{ID: 1, Name: r.name}
	}
	// "RB" de import.roles bate no nome da role rb: não recria.
	p := Build(st, config.Import{Roles: []config.RoleRule{{Role: "RB"}}})
	assert.Empty(t, p.Create)
	require.Len(t, p.Divergent, 4, p.Divergent)
	all := strings.Join(p.Divergent, "\n")
	assert.Contains(t, all, "custom field firmware_version: tipo longtext, esperado text; não vale para dcim.device")
	assert.Contains(t, all, "choice set link_source: faltam os valores mndp, descricao, manual")
	assert.Contains(t, all, `platform zte-titan: ligada ao fabricante "huawei", esperado "zte"`)
	assert.Contains(t, all, `role RB: já existe com o nome "RB" e o slug "rb"; use role: rb em import.roles`)

	// palantir_collect criado à mão com outro padrão: apontado (R13).
	st.CustomFields["palantir_collect"] = netbox.CustomFieldState{Type: "select", ObjectTypes: []string{"dcim.device"}, ChoiceSet: "palantir_collect", Default: "ssh"}
	st.ChoiceSets["palantir_collect"] = netbox.ChoiceSetState{ID: 1, Choices: []string{"api", "ssh"}}
	p = Build(st, config.Import{})
	all = strings.Join(p.Divergent, "\n")
	assert.Contains(t, all, "custom field palantir_collect: padrão ssh, esperado off")
	assert.Contains(t, all, "choice set palantir_collect: faltam os valores off")

	// Platform sem fabricante e slug de role inválido.
	st.Platforms[model.PlatformRouterOSv7] = netbox.BaseItem{ID: 1, Name: "routeros-v7"}
	p = Build(st, config.Import{Roles: []config.RoleRule{{Role: "Core Switch"}, {Role: "rb "}}})
	all = strings.Join(p.Divergent, "\n")
	assert.Contains(t, all, `platform routeros-v7: sem fabricante, esperado "mikrotik"`)
	assert.Contains(t, all, `role "Core Switch" de import.roles: slug inválido`)
	assert.Contains(t, all, `role "rb " de import.roles: slug inválido`, "como no importer, o slug vale como escrito")
	for _, a := range p.Create {
		assert.NotEqual(t, "Core Switch", a.Key)
	}
}

type fakeCreator struct {
	t      *testing.T
	calls  []string
	bodies map[string]map[string]any
	fail   map[string]bool
	next   int
}

func (f *fakeCreator) CreateBase(_ context.Context, mode model.Mode, kind string, body map[string]any) (int, error) {
	key, _ := body["slug"].(string)
	if key == "" {
		key, _ = body["name"].(string)
	}
	f.calls = append(f.calls, string(mode)+" "+kind+" "+key)
	if f.bodies == nil {
		f.bodies = map[string]map[string]any{}
	}
	f.bodies[kind+" "+key] = body
	if f.fail[kind+" "+key] {
		return 0, errors.New("HTTP 400")
	}
	if mode != model.Apply {
		// Gravador chamado em dry-run é falha (R2).
		f.t.Errorf("CreateBase chamado em %s: %s %s", mode, kind, key)
		return 0, nil
	}
	f.next++
	return 100 + f.next, nil
}

func TestApplyResolveReferenciasEIsolaFalhas(t *testing.T) {
	st := vazio()
	st.Manufacturers["zte"] = netbox.BaseItem{ID: 7, Name: "ZTE"}
	st.Manufacturers["dc"] = netbox.BaseItem{ID: 9, Name: "datacom"} // mesmo nome, outro slug
	p := Build(st, config.Import{})
	c := &fakeCreator{t: t, fail: map[string]bool{"manufacturer huawei": true}}
	res := Apply(context.Background(), c, model.Apply, st, p)

	assert.Equal(t, 7, c.bodies["platform zte-zxan"]["manufacturer"], "fabricante existente")
	assert.Equal(t, 9, c.bodies["platform datacom-dmos"]["manufacturer"], "fabricante com outro slug")
	_, sentDC := c.bodies["manufacturer datacom"]
	assert.False(t, sentDC, "nome repetido: não recria")
	mk := c.bodies["platform routeros-v7"]["manufacturer"]
	assert.Greater(t, mk, 100, "fabricante criado nesta execução")
	assert.Greater(t, c.bodies["custom_field palantir_collect"]["choice_set"], 100)
	_, sent := c.bodies["platform huawei-vrp"]
	assert.False(t, sent, "depende do fabricante que falhou: não é enviado")
	assert.Contains(t, res.Failed, "manufacturer huawei: HTTP 400")
	assert.Contains(t, res.Failed, "platform huawei-vrp: depende de manufacturer huawei, que não foi criado")
	assert.Contains(t, res.Created, "role rb")
	assert.Len(t, st.Manufacturers, 2, "estado lido não é alterado")
}

func TestR2_ApplyEmDryRunNaoChamaOGravador(t *testing.T) {
	c := &fakeCreator{t: t}
	res := Apply(context.Background(), c, model.DryRun, vazio(), Build(vazio(), config.Import{}))
	assert.Empty(t, res.Failed)
	assert.Empty(t, res.Created)
	assert.Empty(t, c.calls)
}

func TestBuildNomeDeRoleRepetido(t *testing.T) {
	p := Build(vazio(), config.Import{Roles: []config.RoleRule{{Role: "RB"}, {Role: "core"}, {Role: "Core"}}})
	all := strings.Join(p.Divergent, "\n")
	assert.Contains(t, all, `role "RB" de import.roles: o nome "RB" seria igual ao da role "rb"; use role: rb em import.roles`)
	assert.Contains(t, all, `role "Core" de import.roles: o nome "CORE" seria igual ao da role "core"`)
	k := strings.Join(keys(p), ",")
	assert.Contains(t, k, "role core")
	assert.NotContains(t, k, "role RB")
	assert.NotContains(t, k, "role Core")
}

func TestBuildPlatformPeloNomeConfereOFabricante(t *testing.T) {
	st := vazio()
	st.Platforms["RouterOS-v7"] = netbox.BaseItem{ID: 3, Name: "routeros-v7"}
	all := strings.Join(Build(st, config.Import{}).Divergent, "\n")
	assert.Contains(t, all, `platform routeros-v7: sem fabricante, esperado "mikrotik"`)
	assert.Contains(t, all, `platform routeros-v7: já existe com o nome "routeros-v7" e o slug "RouterOS-v7"`)
}

func TestApplyPrazoEsgotadoNaoTenta(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := &fakeCreator{t: t}
	res := Apply(ctx, c, model.Apply, vazio(), Build(vazio(), config.Import{}))
	assert.Empty(t, c.calls)
	assert.NotEmpty(t, res.Failed)
	assert.Contains(t, res.Failed[0], "não tentada")
}

// O ambiente local cria o cadastro base com o próprio netbox-init
// (deploy/docker/netbox-init.sh); base.py só cria o usuário palantir e as
// permissões. Este teste impede o catálogo de voltar a ser duplicado lá.
func TestBasePyNaoDuplicaOCadastro(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/docker/seed/base.py")
	require.NoError(t, err)
	py := string(raw)
	for _, model := range []string{"CustomField", "CustomFieldChoiceSet", "Tag", "Manufacturer", "Platform", "DeviceRole"} {
		assert.NotContains(t, py, "upsert("+model+",", model)
	}
}

func TestApplyReferenciaSemIdNaoEnvia(t *testing.T) {
	st := vazio()
	st.ChoiceSets["palantir_collect"] = netbox.ChoiceSetState{ID: 0, Choices: []string{"off", "api", "ssh"}}
	c := &fakeCreator{t: t}
	res := Apply(context.Background(), c, model.Apply, st, Build(st, config.Import{}))
	_, sent := c.bodies["custom_field palantir_collect"]
	assert.False(t, sent)
	assert.Contains(t, res.Failed, "custom_field palantir_collect: choice_set palantir_collect não encontrado no NetBox")
}

func TestBuildFabricanteComOutroSlug(t *testing.T) {
	st := vazio()
	st.Manufacturers["mikrotik-inc"] = netbox.BaseItem{ID: 5, Name: "MikroTik"}
	st.Platforms[model.PlatformRouterOSv6] = netbox.BaseItem{ID: 1, Name: "routeros-v6", Parent: "mikrotik-inc"}
	st.Roles["radio-ptp"] = netbox.BaseItem{ID: 2, Name: "PTP"}
	p := Build(st, config.Import{})
	all := strings.Join(p.Divergent, "\n")
	assert.Contains(t, all, `manufacturer mikrotik: já existe com o nome "MikroTik" e o slug "mikrotik-inc"; troque o slug para "mikrotik" no NetBox`)
	assert.NotContains(t, all, "platform routeros-v6", "ligada ao fabricante existente: só o fabricante é apontado")
	assert.Contains(t, all, `role ptp: já existe com o nome "PTP" e o slug "radio-ptp"; troque o slug para "ptp" no NetBox`, "role padrão: não manda mexer em import.roles")
	assert.Equal(t, 5, p.Aliases["mikrotik"])
	for _, a := range p.Create {
		assert.NotEqual(t, "manufacturer mikrotik", a.Kind+" "+a.Key)
	}
}

func TestBuildSlugComOutraCaixaValeMaisQueONome(t *testing.T) {
	st := vazio()
	st.Manufacturers["MikroTik"] = netbox.BaseItem{ID: 1, Name: "MikroTik antigo"}
	st.Manufacturers["mk"] = netbox.BaseItem{ID: 2, Name: "MikroTik"}
	p := Build(st, config.Import{})
	assert.Equal(t, 1, p.Aliases["mikrotik"])
}
