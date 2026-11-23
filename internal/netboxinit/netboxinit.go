// Package netboxinit deixa o NetBox pronto para a importação (M2.5, emenda
// ao ADR 0006): cria o cadastro base de que o Palantir precisa (choice sets,
// custom fields, tags, fabricantes, platforms e as roles citadas em
// import.roles). Só cria: objeto existente diferente do esperado é apontado
// e nunca alterado, e nada é apagado (R4). Sites e o usuário de serviço
// palantir continuam manuais.
package netboxinit

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
)

// Definições do cadastro base. O ambiente local usa este mesmo comando
// (deploy/docker/netbox-init.sh), sem cópia do cadastro em outro lugar.

type choiceSet struct {
	name    string
	choices []string
}

type customField struct {
	name, label, typ, choiceSet, objectType string
	def                                     any
}

type role struct {
	slug, name, color string
	fromRule          bool // citada em import.roles (e não uma das padrão)
}

// Nomes dos custom fields que o Palantir lê ou grava (o de firmware é o
// destino de model.FieldFirmware, decisão de 2026-11-11).
const (
	cfCollect    = "palantir_collect"
	cfCredential = "credential_profile" //nolint:gosec // nome do custom field, não credencial
)

var choiceSets = []choiceSet{
	{cfCollect, []string{string(config.CollectOff), string(config.CollectAPI), string(config.CollectSSH)}},
	{model.FieldLinkSource, []string{string(model.LinkLLDP), string(model.LinkCDP), string(model.LinkMNDP),
		string(model.LinkDescricao), string(model.LinkManual)}},
}

var customFields = []customField{
	{cfCollect, "Coleta direta do Palantir", "select", cfCollect, "dcim.device", string(config.CollectOff)},
	{cfCredential, "Perfil de credenciais", "text", "", "dcim.device", nil},
	{model.FieldLibreNMSID, "ID no LibreNMS", "integer", "", "dcim.device", nil},
	{model.FieldNetdiscoIP, "IP no Netdisco", "text", "", "dcim.device", nil},
	{model.FieldLastSeen, "Visto pela última vez", "datetime", "", "dcim.device", nil},
	{model.CustomFieldFirmware, "Versão de firmware", "text", "", "dcim.device", nil},
	{model.FieldLinkSource, "Origem do enlace", "select", model.FieldLinkSource, "dcim.cable", nil},
}

// defaultRoles existem mesmo sem regra em import.roles.
var defaultRoles = []role{
	{slug: "rb", name: "RB", color: "2196f3"},
	{slug: "sw", name: "SW", color: "ff9800"},
	{slug: "olt", name: "OLT", color: "9c27b0"},
	{slug: "ptp", name: "PTP", color: "607d8b"},
}

// roleColor é a cor das roles criadas a partir de import.roles.
const roleColor = "9e9e9e"

// Action é um objeto a criar. Ref, quando preenchido, é o campo do corpo
// que recebe o id de outro objeto do cadastro (choice set do custom field,
// fabricante da platform), resolvido na hora de gravar.
type Action struct {
	Kind, Key string
	Body      map[string]any
	Ref       *Ref
}

// Ref aponta para outro objeto do cadastro base.
type Ref struct{ Field, Kind, Key string }

// Plan é o resultado da comparação com o NetBox.
type Plan struct {
	Create    []Action
	Existing  int
	Divergent []string // objetos existentes diferentes do esperado; não são alterados
	// Aliases: id do fabricante esperado que existe com outro slug, por
	// slug esperado, para a platform dele apontar para o existente.
	Aliases      map[string]int
	MissingSites []string // sites de import.sites que não existem (criação manual)
}

// Build compara o cadastro esperado com o do NetBox. As ações saem na
// ordem de criação: o que é referenciado (choice set, fabricante) vem
// antes de quem o referencia.
func Build(st *netbox.BaseState, imp config.Import) Plan {
	var p Plan
	add := func(a Action) { p.Create = append(p.Create, a) }
	diverge := func(format string, a ...any) { p.Divergent = append(p.Divergent, fmt.Sprintf(format, a...)) }
	aliasSlug := map[string]string{} // fabricante esperado -> slug do existente com o mesmo nome
	// exists confere o slug e, sem ele, o nome (o NetBox exige os dois
	// únicos): um objeto com o mesmo nome e outro slug não é recriado, e
	// a importação, que procura pelo slug, não o encontraria. hint é a
	// orientação para resolver; vazio usa "troque o slug no NetBox".
	idx := map[string]*nameIndex{}
	index := func(kind string, items map[string]netbox.BaseItem) *nameIndex {
		if idx[kind] == nil {
			idx[kind] = newNameIndex(items)
		}
		return idx[kind]
	}
	exists := func(kind string, items map[string]netbox.BaseItem, slug, name, hint string) bool {
		if _, ok := items[slug]; ok {
			p.Existing++
			return true
		}
		other, it, ok := index(kind, items).find(slug, name)
		if !ok {
			return false
		}
		p.Existing++
		if kind == netbox.BaseManufacturer {
			if p.Aliases == nil {
				p.Aliases = map[string]int{}
			}
			p.Aliases[slug], aliasSlug[slug] = it.ID, other
		}
		if hint == "" {
			hint = fmt.Sprintf("troque o slug para %q no NetBox", slug)
		}
		diverge("%s %s: já existe com o nome %q e o slug %q; %s", kind, slug, it.Name, other, strings.ReplaceAll(hint, "{slug}", other))
		return true
	}

	for _, c := range choiceSets {
		if cur, ok := st.ChoiceSets[c.name]; ok {
			p.Existing++
			// Os valores do Palantir nunca vêm de base_choices: confere sempre.
			if missing := missingChoices(c.choices, cur.Choices); len(missing) > 0 {
				diverge("choice set %s: faltam os valores %s", c.name, strings.Join(missing, ", "))
			}
			continue
		}
		var extra [][2]string
		for _, v := range c.choices {
			extra = append(extra, [2]string{v, v})
		}
		add(Action{Kind: netbox.BaseChoiceSet, Key: c.name, Body: map[string]any{"name": c.name, "extra_choices": extra}})
	}
	for _, f := range customFields {
		cur, ok := st.CustomFields[f.name]
		if ok {
			p.Existing++
			if d := fieldDivergence(f, cur); d != "" {
				diverge("custom field %s: %s", f.name, d)
			}
			continue
		}
		body := map[string]any{"name": f.name, "label": f.label, "type": f.typ, "object_types": []string{f.objectType}}
		if f.def != nil {
			body["default"] = f.def
		}
		a := Action{Kind: netbox.BaseCustomField, Key: f.name, Body: body}
		if f.choiceSet != "" {
			a.Ref = &Ref{Field: "choice_set", Kind: netbox.BaseChoiceSet, Key: f.choiceSet}
		}
		add(a)
	}
	for _, t := range model.BaseTags() {
		if exists(netbox.BaseTag, st.Tags, t.Slug, t.Name, "") {
			continue
		}
		add(Action{Kind: netbox.BaseTag, Key: t.Slug, Body: map[string]any{"name": t.Name, "slug": t.Slug, "color": t.Color, "description": t.Description}})
	}
	platforms := model.KnownPlatforms()
	vendors := map[string]string{}
	for _, pl := range platforms {
		v, _ := model.PlatformVendor(pl)
		vendors[v.Slug] = v.Name
	}
	for _, slug := range slices.Sorted(maps.Keys(vendors)) {
		if exists(netbox.BaseManufacturer, st.Manufacturers, slug, vendors[slug], "") {
			continue
		}
		add(Action{Kind: netbox.BaseManufacturer, Key: slug, Body: map[string]any{"name": vendors[slug], "slug": slug}})
	}
	for _, slug := range platforms {
		v, _ := model.PlatformVendor(slug)
		want := v.Slug
		// Ligada ao fabricante esperado ou ao existente com o mesmo nome
		// (essa divergência já foi apontada no fabricante). A platform
		// achada pelo nome, com outro slug, também é conferida.
		cur, ok := st.Platforms[slug]
		if !ok {
			_, cur, ok = index(netbox.BasePlatform, st.Platforms).find(slug, slug)
		}
		if ok && cur.Parent != want && (cur.Parent == "" || cur.Parent != aliasSlug[want]) {
			if cur.Parent == "" {
				diverge("platform %s: sem fabricante, esperado %q", slug, want)
			} else {
				diverge("platform %s: ligada ao fabricante %q, esperado %q", slug, cur.Parent, want)
			}
		}
		if exists(netbox.BasePlatform, st.Platforms, slug, slug, "") {
			continue
		}
		add(Action{Kind: netbox.BasePlatform, Key: slug, Body: map[string]any{"name": slug, "slug": slug},
			Ref: &Ref{Field: "manufacturer", Kind: netbox.BaseManufacturer, Key: want}})
	}
	plannedRoleNames := map[string]string{} // nome em minúsculas -> slug
	for _, r := range roles(imp) {
		// Como o importer, o slug da regra vale como escrito: com espaço ou
		// outro caractere, o NetBox recusaria a role e a importação não a
		// encontraria.
		// Build também roda sem config.Load (testes): confere aqui também.
		if !config.ValidSlug(r.slug) {
			diverge("role %q de import.roles: slug inválido para o NetBox (use letras, números, - e _)", r.slug)
			continue
		}
		hint := ""
		if r.fromRule {
			hint = "use role: {slug} em import.roles"
		}
		if exists(netbox.BaseRole, st.Roles, r.slug, r.name, hint) {
			continue
		}
		// O NetBox exige nome único: uma regra "RB" ao lado da padrão rb
		// daria duas roles "RB".
		if other, dup := plannedRoleNames[strings.ToLower(r.name)]; dup {
			diverge("role %q de import.roles: o nome %q seria igual ao da role %q; use role: %s em import.roles", r.slug, r.name, other, other)
			continue
		}
		plannedRoleNames[strings.ToLower(r.name)] = r.slug
		add(Action{Kind: netbox.BaseRole, Key: r.slug, Body: map[string]any{"name": r.name, "slug": r.slug, "color": r.color}})
	}
	seen := map[string]bool{}
	for i, s := range imp.Sites {
		if _, ok := st.Sites[s.Site]; ok || seen[s.Site] || s.Site == "" {
			continue
		}
		seen[s.Site] = true
		p.MissingSites = append(p.MissingSites, fmt.Sprintf("%q (import.sites[%d])", s.Site, i))
	}
	return p
}

// nameIndex acha, sem diferenciar maiúsculas, o objeto com o nome esperado
// ou com o slug esperado escrito de outra forma, sem percorrer a lista a
// cada busca. O slug escrito com outra caixa vale mais que o nome: é o
// mesmo objeto, e o nome pode ter sido reaproveitado em outro.
type nameIndex struct {
	items         map[string]netbox.BaseItem
	byName, bySlg map[string]string // em minúsculas -> slug
}

func newNameIndex(items map[string]netbox.BaseItem) *nameIndex {
	ix := &nameIndex{items: items, byName: map[string]string{}, bySlg: map[string]string{}}
	for _, slug := range slices.Sorted(maps.Keys(items)) {
		if n := strings.ToLower(items[slug].Name); ix.byName[n] == "" {
			ix.byName[n] = slug
		}
		if s := strings.ToLower(slug); ix.bySlg[s] == "" {
			ix.bySlg[s] = slug
		}
	}
	return ix
}

func (ix *nameIndex) find(slug, name string) (string, netbox.BaseItem, bool) {
	found := ix.bySlg[strings.ToLower(slug)]
	if found == "" {
		found = ix.byName[strings.ToLower(name)]
	}
	if found == "" {
		return "", netbox.BaseItem{}, false
	}
	return found, ix.items[found], true
}

// missingChoices são os valores esperados que o choice set não tem.
func missingChoices(want, have []string) []string {
	var out []string
	for _, v := range want {
		if !slices.Contains(have, v) {
			out = append(out, v)
		}
	}
	return out
}

// roles são as padrão mais as citadas em import.roles, sem repetir. O nome
// de uma role nova é o slug em maiúsculas; pode ser trocado no NetBox, e o
// Palantir não volta a mexer. O slug da regra vale como escrito, como no
// importer (config.Import.RoleFor).
func roles(imp config.Import) []role {
	out := slices.Clone(defaultRoles)
	have := map[string]bool{}
	for _, r := range out {
		have[r.slug] = true
	}
	for _, rule := range imp.Roles {
		if rule.Role == "" || have[rule.Role] {
			continue
		}
		have[rule.Role] = true
		out = append(out, role{slug: rule.Role, name: strings.ToUpper(rule.Role), color: roleColor, fromRule: true})
	}
	return out
}

func fieldDivergence(f customField, cur netbox.CustomFieldState) string {
	var d []string
	if cur.Type != "" && cur.Type != f.typ {
		d = append(d, fmt.Sprintf("tipo %s, esperado %s", cur.Type, f.typ))
	}
	if !slices.Contains(cur.ObjectTypes, f.objectType) {
		d = append(d, fmt.Sprintf("não vale para %s (vale para %s)", f.objectType, strings.Join(cur.ObjectTypes, ", ")))
	}
	if f.choiceSet != "" && cur.ChoiceSet != f.choiceSet {
		d = append(d, fmt.Sprintf("choice set %q, esperado %q", cur.ChoiceSet, f.choiceSet))
	}
	// O padrão importa: palantir_collect precisa nascer "off" (R13).
	if f.def != nil && cur.Default != f.def {
		d = append(d, fmt.Sprintf("padrão %v, esperado %v", cur.Default, f.def))
	}
	return strings.Join(d, "; ")
}

// Creator grava um objeto do cadastro base (netbox.Store.CreateBase).
type Creator interface {
	CreateBase(ctx context.Context, mode model.Mode, kind string, body map[string]any) (int, error)
}

// Result é o que Apply fez.
type Result struct {
	Created []string // "kind key"
	Failed  []string // "kind key: erro"
}

// Apply cria os objetos do plano na ordem de dependência. Uma falha não
// interrompe as outras; quem depende do objeto que falhou também falha,
// sem ser enviado. Em dry-run o gravador nem é chamado (R2).
func Apply(ctx context.Context, c Creator, mode model.Mode, st *netbox.BaseState, p Plan) Result {
	if mode != model.Apply {
		return Result{}
	}
	// Ids dos objetos referenciados: os que já existem e os criados aqui.
	ids := map[string]map[string]int{netbox.BaseChoiceSet: {}, netbox.BaseManufacturer: {}}
	for name, cs := range st.ChoiceSets {
		ids[netbox.BaseChoiceSet][name] = cs.ID
	}
	for slug, m := range st.Manufacturers {
		ids[netbox.BaseManufacturer][slug] = m.ID
	}
	failed := map[string]bool{}
	var res Result
	for _, a := range p.Create {
		if err := ctx.Err(); err != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s %s: não tentada: %v", a.Kind, a.Key, err))
			continue
		}
		body := maps.Clone(a.Body)
		if a.Ref != nil {
			if failed[a.Ref.Kind+" "+a.Ref.Key] {
				res.Failed = append(res.Failed, fmt.Sprintf("%s %s: depende de %s %s, que não foi criado", a.Kind, a.Key, a.Ref.Kind, a.Ref.Key))
				failed[a.Kind+" "+a.Key] = true
				continue
			}
			id := ids[a.Ref.Kind][a.Ref.Key]
			if id <= 0 && a.Ref.Kind == netbox.BaseManufacturer {
				id = p.Aliases[a.Ref.Key]
			}
			if id <= 0 {
				// Sem id conhecido (o objeto existe com outro slug, ou o NetBox
				// não devolveu o id): não envia um corpo com referência 0.
				res.Failed = append(res.Failed, fmt.Sprintf("%s %s: %s %s não encontrado no NetBox", a.Kind, a.Key, a.Ref.Kind, a.Ref.Key))
				failed[a.Kind+" "+a.Key] = true
				continue
			}
			body[a.Ref.Field] = id
		}
		id, err := c.CreateBase(ctx, mode, a.Kind, body)
		if err != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s %s: %v", a.Kind, a.Key, err))
			failed[a.Kind+" "+a.Key] = true
			continue
		}
		if m, ok := ids[a.Kind]; ok {
			m[a.Key] = id
		}
		res.Created = append(res.Created, a.Kind+" "+a.Key)
	}
	return res
}
