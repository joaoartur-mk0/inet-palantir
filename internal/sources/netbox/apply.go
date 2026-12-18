package netbox

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// ErrProtectedField é a mudança num campo protegido de um objeto que já
// existe (R5, ADR 0006).
var ErrProtectedField = errors.New("campo protegido num objeto existente (R5)")

// ErrInvalidChange é uma mudança que não pode ser gravada: tipo de objeto,
// campo ou valor fora do que o Palantir grava.
var ErrInvalidChange = errors.New("mudança inválida")

// group é um objeto a criar ou atualizar, com todas as suas mudanças.
type group struct {
	kind    string
	op      model.Op
	key     string
	id      int
	changes []model.Change
	fields  map[string]string
	primary bool // só o IP primário do device (PATCH próprio)
}

// Apply grava o plano no NetBox (ADR 0006). Em dry-run nada é enviado:
// registra a intenção e devolve o plano (R2). O lote inteiro é validado
// antes de qualquer gravação; campo protegido de objeto existente é erro
// (R5), exceto o campo do portal num device do cadastro (ADR 0010). Os objetos são gravados em ordem de dependência (cadastro base,
// VLANs, devices, interfaces, IPs, primário, cabos); a falha de um não para
// os outros, e o que dependia dele também falha (R11). Não há exclusão (R4).
func (s *Store) Apply(ctx context.Context, plan model.Plan, mode model.Mode) (model.ApplyResult, error) {
	res := model.ApplyResult{Mode: mode}
	if err := mode.Validate(); err != nil {
		return res, err
	}
	changes := slices.DeleteFunc(slices.Clone(plan.Changes), func(c model.Change) bool {
		// Valor vazio em serial ou firmware é "a fonte não informou": não
		// apaga o cadastrado e não trava as demais.
		if noValue(c) {
			s.log.WarnContext(ctx, "netbox: mudança sem valor ignorada (não apaga o cadastrado)",
				"objeto", c.Key, "id", c.ObjectID, "campo", c.Field)
			return true
		}
		return false
	})
	groups, err := groupChanges(changes)
	if err != nil {
		return res, err
	}
	w := &writer{s: s, plan: plan, ids: map[string]int{}, created: map[string]int{}, ifTags: map[string][]string{}}
	maps.Copy(w.ifTags, plan.IfTags) // plano sem IfTags: o mapa existe mesmo assim
	w.creates, w.updates = w.routes()
	for k, v := range plan.Refs {
		w.ids[k] = v
	}
	// Validação do lote: monta todos os corpos com referências fictícias.
	var errs []error
	for _, g := range groups {
		if _, err := w.body(g, func(string, string) (int, bool) { return 1, true }); err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", g.kind, g.key, err))
		}
	}
	if len(errs) > 0 {
		return res, errors.Join(errs...)
	}

	if mode == model.DryRun {
		for _, g := range groups {
			s.log.InfoContext(ctx, "netbox (dry-run): mudança não enviada", "tipo", g.kind, "op", string(g.op),
				"objeto", g.key, "id", g.id, "campos", len(g.changes))
		}
		for _, g := range groups {
			res.Planned = append(res.Planned, g.changes...) // repetidas contam uma vez, como no apply
		}
		return res, nil
	}

	for i, g := range groups {
		// Prazo estourado ou cancelamento: o resto não é tentado, um a um.
		if err := ctx.Err(); err != nil {
			s.log.ErrorContext(ctx, "netbox: gravação interrompida", "pendentes", len(groups)-i, "erro", err.Error())
			for _, rest := range groups[i:] {
				for _, c := range rest.changes {
					res.Failed = append(res.Failed, model.FailedChange{Change: c, Error: NotTriedPrefix + err.Error()})
				}
			}
			break
		}
		if err := w.write(ctx, g); err != nil {
			s.log.ErrorContext(ctx, "netbox: mudança não gravada", "tipo", g.kind, "op", string(g.op), "objeto", g.key, "erro", err.Error())
			for _, c := range g.changes {
				res.Failed = append(res.Failed, model.FailedChange{Change: c, Error: err.Error()})
			}
			continue
		}
		s.log.InfoContext(ctx, "netbox: mudança gravada", "tipo", g.kind, "op", string(g.op), "objeto", g.key, "campos", len(g.changes))
		res.Applied = append(res.Applied, g.changes...)
	}
	if len(w.created) > 0 {
		res.Created = w.created
	}
	if n := len(res.Failed); n > 0 {
		return res, fmt.Errorf("netbox: %d mudanças não gravadas", n)
	}
	return res, nil
}

// noValue: serial e firmware vazios de um device existente não são gravados.
func noValue(c model.Change) bool {
	return c.Kind == model.KindDevice && c.Op == model.OpUpdate &&
		(c.Field == model.FieldSerial || c.Field == model.FieldFirmware) && strings.TrimSpace(c.To) == ""
}

// kindOrder lista os tipos aceitos; a ordem de gravação é a de rank.
var kindOrder = map[string]int{
	model.KindManufacturer: 0, model.KindPlatform: 1, model.KindTag: 2, model.KindDeviceType: 3, model.KindVLAN: 4,
	model.KindDevice: 5, model.KindInterface: 7, model.KindIP: 9,
	// Conexões (M4.7): o bundle antes dos cabos que apontam para ele.
	model.KindCableBundle: 12, model.KindCable: 13, model.KindWirelessLink: 14,
}

// updatable são os tipos com rota de atualização (routes). Cabo e wireless
// link só mudam de status ou ganham bundle (M4.7).
var updatable = map[string]bool{model.KindDevice: true, model.KindInterface: true, model.KindIP: true,
	model.KindCable: true, model.KindWirelessLink: true}

// linkStatuses são os status que o Palantir grava numa conexão: retirar é
// decommissioning, nunca apagar (R4).
var linkStatuses = []string{model.LinkConnected, model.LinkDecommissioning}

// rank é a posição de gravação: cada objeto só referencia objetos de
// posição anterior.
func rank(g *group) int {
	switch {
	case g.kind == model.KindInterface && g.op == model.OpUpdate && g.fields[model.FieldType] != "":
		return 6 // porta que vira LAG antes das membros que apontam para ela
	case g.kind == model.KindInterface && g.op == model.OpUpdate:
		return 8
	case g.kind == model.KindIP && g.op == model.OpUpdate:
		return 10
	case g.kind == model.KindDevice && g.op == model.OpUpdate:
		return 11 // depois dos IPs: o primário precisa do IP atribuído
	}
	return kindOrder[g.kind]
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ifDepths dá a cada criação de interface a profundidade da cadeia de pais
// (lag ou parent) criados na mesma gravação: o pai é gravado antes do filho,
// qualquer que seja a ordem alfabética.
func ifDepths(groups []*group) map[*group]int {
	byKey := map[string]*group{}
	for _, g := range groups {
		if g.kind == model.KindInterface && g.op == model.OpCreate {
			byKey[g.key] = g
		}
	}
	depth := map[*group]int{}
	var walk func(g *group, seen int) int
	walk = func(g *group, seen int) int {
		if d, ok := depth[g]; ok {
			return d
		}
		d := 0
		for _, f := range []string{model.FieldLAG, model.FieldParent} {
			if parent, ok := byKey[g.fields[f]]; ok && parent != g && seen < len(byKey) {
				d = max(d, walk(parent, seen+1)+1)
			}
		}
		depth[g] = d
		return d
	}
	for _, g := range byKey {
		walk(g, 0)
	}
	return depth
}

// portalOwned diz se a mudança é a de um campo do portal num device do
// cadastro (ADR 0010): só ela muda nome, site, role e tags de um device que
// já existe no NetBox; para o resto, a lista da R5 continua fechada.
func portalOwned(c model.Change) bool {
	return c.Kind == model.KindDevice && c.Op == model.OpUpdate && c.Origin == model.OriginPortal
}

// groupChanges junta as mudanças por objeto, recusa campo protegido em
// objeto existente e mudanças conflitantes, e ordena por dependência.
func groupChanges(changes []model.Change) ([]*group, error) {
	type gkey struct {
		kind string
		op   model.Op
		key  string
		sub  string
	}
	byKey := map[gkey]*group{}
	var order []*group
	var errs []error
	for _, c := range changes {
		if _, ok := kindOrder[c.Kind]; !ok {
			errs = append(errs, fmt.Errorf("%s %q: tipo de objeto desconhecido: %w", c.Kind, c.Key, ErrInvalidChange))
			continue
		}
		if c.Op != model.OpCreate && c.Op != model.OpUpdate {
			errs = append(errs, fmt.Errorf("%s %q: operação %q: %w", c.Kind, c.Key, c.Op, ErrInvalidChange))
			continue
		}
		if c.Op == model.OpUpdate && !updatable[c.Kind] {
			// Sem rota de PATCH: recusado aqui, antes de qualquer gravação,
			// e não no meio do lote.
			errs = append(errs, fmt.Errorf("%s %q: atualizar este tipo de objeto: %w", c.Kind, c.Key, ErrInvalidChange))
			continue
		}
		if c.Op == model.OpUpdate && model.IsProtected(c.Field) && !portalOwned(c) {
			errs = append(errs, fmt.Errorf("%s %q: %s: %w", c.Kind, c.Key, c.Field, ErrProtectedField))
			continue
		}
		// O IP primário vai num PATCH próprio: se o IP não puder ser
		// resolvido, as outras mudanças do device são gravadas mesmo assim.
		// A troca de tipo de uma interface (para lag) também: é gravada
		// antes das membros e não pode depender de nada criado depois.
		sub := ""
		switch {
		case c.Field == model.FieldPrimaryIP:
			sub = model.FieldPrimaryIP
		case c.Kind == model.KindInterface && c.Op == model.OpUpdate && c.Field == model.FieldType:
			sub = model.FieldType
		}
		k := gkey{c.Kind, c.Op, c.Key, sub}
		g, ok := byKey[k]
		if !ok {
			g = &group{kind: c.Kind, op: c.Op, key: c.Key, fields: map[string]string{}, primary: sub == model.FieldPrimaryIP}
			byKey[k] = g
			order = append(order, g)
		}
		if g.id == 0 {
			g.id = c.ObjectID
		}
		if prev, dup := g.fields[c.Field]; dup {
			// Duas mudanças no mesmo campo com valores diferentes: a última
			// não pode vencer em silêncio. Repetida e igual conta uma vez.
			if prev != c.To {
				errs = append(errs, fmt.Errorf("%s %q: %s: mudanças conflitantes (%q e %q)", c.Kind, c.Key, c.Field, prev, c.To))
			}
			continue
		}
		g.fields[c.Field] = c.To
		g.changes = append(g.changes, c)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	depth := ifDepths(order)
	slices.SortStableFunc(order, func(a, b *group) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(depth[a], depth[b]), cmp.Compare(a.kind, b.kind),
			cmp.Compare(a.key, b.key), cmp.Compare(boolInt(a.primary), boolInt(b.primary)))
	})
	return order, nil
}

type writer struct {
	s    *Store
	plan model.Plan
	ids  map[string]int // RefKey → id, incluindo o que esta gravação criou
	// created são só os ids criados nesta gravação.
	created map[string]int
	// ifTags são as tags atuais das interfaces: as do snapshot, relidas do
	// NetBox logo antes de gravar porta-inativa.
	ifTags  map[string][]string
	creates map[string]route[createFn]
	updates map[string]route[updateFn]
}

// route é a rota de criação ou de atualização de um tipo de objeto.
type route[F any] struct {
	path string
	fn   F
}

func (w *writer) resolve(kind, key string) (int, bool) {
	id, ok := w.ids[model.RefKey(kind, key)]
	return id, ok && id > 0
}

// Prefixos das mensagens de FailedChange que não vêm do NetBox, para quem
// mostra as falhas separar a causa das consequências.
const (
	// RefErrorPrefix: a mudança dependia de um objeto cuja gravação falhou.
	RefErrorPrefix = "referência não resolvida: "
	// NotTriedPrefix: o prazo acabou antes de a mudança ser enviada.
	NotTriedPrefix = "não tentada: "
)

// errRef é a referência a um objeto que não existe nem foi criado (a
// criação dele falhou nesta mesma gravação).
type errRef struct{ kind, key string }

func (e errRef) Error() string {
	return fmt.Sprintf("%s%s %q", RefErrorPrefix, e.kind, e.key)
}

// body monta o corpo JSON do POST ou PATCH. resolve leva a chave natural de
// um objeto referenciado ao id no NetBox.
func (w *writer) body(g *group, resolve func(kind, key string) (int, bool)) (map[string]any, error) {
	b := map[string]any{}
	cf := map[string]any{}
	ref := func(kind, key string) (any, error) {
		if key == "" {
			return nil, nil // limpar é null
		}
		id, ok := resolve(kind, key)
		if !ok {
			return nil, errRef{kind, key}
		}
		return id, nil
	}
	setRef := func(name, kind, key string) error {
		v, err := ref(kind, key)
		if err != nil {
			return err
		}
		b[name] = v
		return nil
	}
	tagIDs := func(slugs []string) ([]int, error) {
		out := []int{}
		for _, s := range slugs {
			id, ok := resolve(model.KindTag, s)
			if !ok {
				return nil, errRef{model.KindTag, s}
			}
			out = append(out, id)
		}
		slices.Sort(out)
		return out, nil
	}
	fields := slices.Sorted(maps.Keys(g.fields))
	for _, f := range fields {
		v := g.fields[f]
		if err := w.setField(g, f, v, b, cf, ref, setRef, tagIDs); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
	}
	if g.op == model.OpCreate {
		switch g.kind {
		case model.KindManufacturer, model.KindPlatform, model.KindTag, model.KindDeviceType:
			b["slug"] = g.key
		case model.KindVLAN, model.KindIP, model.KindDevice:
			if _, ok := b["status"]; !ok {
				b["status"] = "active"
			}
		case model.KindCable, model.KindWirelessLink:
			if _, ok := b["status"]; !ok {
				b["status"] = model.LinkConnected
			}
		}
	}
	if len(cf) > 0 {
		b["custom_fields"] = cf
	}
	return b, nil
}

func atoi(v string, minimum int) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < minimum {
		return 0, fmt.Errorf("número inválido %q: %w", v, ErrInvalidChange)
	}
	return n, nil
}

var validModes = []string{"access", "tagged", "tagged-all"}

//nolint:gocyclo // um caso por campo gravável, na mesma ordem de model.Field*
func (w *writer) setField(g *group, f, v string, b, cf map[string]any, ref func(kind, key string) (any, error),
	setRef func(name, kind, key string) error, tagIDs func([]string) ([]int, error)) error {
	switch {
	case f == model.FieldName && g.kind == model.KindDeviceType:
		b["model"] = v
	case f == model.FieldName, f == model.FieldDescription, f == "color":
		b[f] = v
	case f == model.FieldStatus && (g.kind == model.KindCable || g.kind == model.KindWirelessLink):
		if !slices.Contains(linkStatuses, v) {
			return fmt.Errorf("status de conexão %q: %w", v, ErrInvalidChange)
		}
		b["status"] = v
	case f == model.FieldStatus:
		b["status"] = v
	case f == model.FieldBundle:
		return setRef("bundle", model.KindCableBundle, v)
	case (f == model.FieldA || f == model.FieldB) && g.kind == model.KindWirelessLink:
		id, err := ref(model.KindInterface, v)
		if err != nil {
			return err
		}
		if id == nil {
			return fmt.Errorf("ponta do wireless link vazia: %w", ErrInvalidChange)
		}
		b["interface_"+f] = id
	case f == model.FieldSerial:
		b["serial"] = strings.TrimSpace(v)
	case f == model.FieldFirmware:
		// Custom field firmware_version do cadastro base (decisão de 2026-11-11).
		cf[model.CustomFieldFirmware] = strings.TrimSpace(v)
	case f == model.FieldCredentialProfile && g.kind == model.KindDevice:
		// Só o nome do perfil; a credencial fica no secrets.yaml (R10).
		if v == "" {
			cf[model.FieldCredentialProfile] = nil
			return nil
		}
		cf[model.FieldCredentialProfile] = strings.TrimSpace(v)
	case f == model.FieldLibreNMSID:
		if v == "" {
			cf["librenms_id"] = nil
			return nil
		}
		n, err := atoi(v, 1)
		if err != nil {
			return err
		}
		cf["librenms_id"] = n
	case f == model.FieldNetdiscoIP:
		if v == "" {
			cf["netdisco_ip"] = nil // limpar é null
			return nil
		}
		if _, err := netip.ParseAddr(v); err != nil {
			return fmt.Errorf("IP do Netdisco inválido %q: %w", v, ErrInvalidChange)
		}
		cf["netdisco_ip"] = v
	case f == model.FieldLastSeen:
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return fmt.Errorf("data inválida %q (use RFC 3339): %w", v, ErrInvalidChange)
		}
		cf["last_seen"] = t.UTC().Format(time.RFC3339)
	case f == model.FieldLinkSource:
		cf[model.FieldLinkSource] = v
	case f == model.FieldSite || f == model.FieldRole:
		return setRef(f, f, v)
	case f == model.FieldDeviceType:
		return setRef("device_type", model.KindDeviceType, v)
	case f == model.FieldPlatform:
		return setRef("platform", model.KindPlatform, v)
	case f == model.FieldManufacturer:
		return setRef("manufacturer", model.KindManufacturer, v)
	case f == model.FieldDevice:
		return setRef("device", model.KindDevice, v)
	case f == model.FieldPrimaryIP:
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return fmt.Errorf("IP primário inválido %q: %w", v, ErrInvalidChange)
		}
		name := "primary_ip4"
		if !p.Addr().Is4() {
			name = "primary_ip6"
		}
		return setRef(name, model.KindIP, v)
	case f == model.FieldType:
		b["type"] = v
	case f == model.FieldEnabled:
		on, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("booleano inválido %q: %w", v, ErrInvalidChange)
		}
		b["enabled"] = on
	case f == model.FieldMTU:
		n, err := atoi(v, 1)
		if err != nil {
			return err
		}
		b["mtu"] = n
	case f == model.FieldSpeed:
		n, err := atoi(v, 1)
		if err != nil {
			return err
		}
		b["speed"] = int64(n) * 1000 // Mbps → kbps
	case f == model.FieldMode:
		if !slices.Contains(validModes, v) {
			return fmt.Errorf("modo %q: %w", v, ErrInvalidChange)
		}
		b["mode"] = v
	case f == model.FieldUntaggedVLAN:
		return setRef("untagged_vlan", model.KindVLAN, v)
	case f == model.FieldTaggedVLANs:
		ids := []any{}
		for _, vid := range strings.Split(v, ",") {
			if vid = strings.TrimSpace(vid); vid == "" {
				continue
			}
			if _, err := atoi(vid, 1); err != nil {
				return err
			}
			id, err := ref(model.KindVLAN, vid)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		b["tagged_vlans"] = ids
	case f == model.FieldLAG || f == model.FieldParent:
		return setRef(f, model.KindInterface, v)
	case f == model.FieldInactive:
		on, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("booleano inválido %q: %w", v, ErrInvalidChange)
		}
		// O NetBox troca a lista inteira: as tags atuais ficam, só
		// porta-inativa entra ou sai (ADR 0006, item 6).
		tags := slices.DeleteFunc(slices.Clone(w.ifTags[g.key]), func(t string) bool { return t == model.TagInactivePort })
		if on {
			tags = append(tags, model.TagInactivePort)
		}
		ids, err := tagIDs(tags)
		if err != nil {
			return err
		}
		b["tags"] = ids
	case f == model.FieldTags:
		// Num device existente, só a mudança do portal troca a lista
		// (ADR 0010); a lista vem inteira, com as tags que ficam.
		if g.op != model.OpCreate && !slices.ContainsFunc(g.changes, func(c model.Change) bool {
			return c.Field == model.FieldTags && portalOwned(c)
		}) {
			return ErrProtectedField
		}
		var slugs []string
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				slugs = append(slugs, s)
			}
		}
		ids, err := tagIDs(slugs)
		if err != nil {
			return err
		}
		b["tags"] = ids
	case f == model.FieldVID:
		n, err := atoi(v, 1)
		if err != nil || n > 4094 {
			return fmt.Errorf("VID inválido %q: %w", v, ErrInvalidChange)
		}
		b["vid"] = n
	case f == model.FieldAddress:
		if _, err := netip.ParsePrefix(v); err != nil {
			return fmt.Errorf("endereço inválido %q: %w", v, ErrInvalidChange)
		}
		b["address"] = v
	case f == model.FieldInterface:
		if err := setRef("assigned_object_id", model.KindInterface, v); err != nil {
			return err
		}
		b["assigned_object_type"] = "dcim.interface"
	case f == model.FieldA || f == model.FieldB:
		id, err := ref(model.KindInterface, v)
		if err != nil {
			return err
		}
		if id == nil {
			return fmt.Errorf("ponta do cabo vazia: %w", ErrInvalidChange)
		}
		b[f+"_terminations"] = []map[string]any{{"object_type": "dcim.interface", "object_id": id}}
	default:
		return fmt.Errorf("campo %q: %w", f, ErrInvalidChange)
	}
	return nil
}

type (
	createFn func(ctx context.Context, contentType string, body io.Reader, reqEditors ...nbapi.RequestEditorFn) (*http.Response, error)
	updateFn func(ctx context.Context, id int64, contentType string, body io.Reader, reqEditors ...nbapi.RequestEditorFn) (*http.Response, error)
)

// routes liga cada tipo de objeto à rota de criação e de atualização do
// cliente gerado. Não há rota de exclusão (R4).
func (w *writer) routes() (map[string]route[createFn], map[string]route[updateFn]) {
	c := w.s.api.ClientInterface
	creates := map[string]route[createFn]{
		model.KindManufacturer: {"/api/dcim/manufacturers/", c.DcimManufacturersCreateWithBody},
		model.KindPlatform:     {"/api/dcim/platforms/", c.DcimPlatformsCreateWithBody},
		model.KindTag:          {"/api/extras/tags/", c.ExtrasTagsCreateWithBody},
		model.KindDeviceType:   {"/api/dcim/device-types/", c.DcimDeviceTypesCreateWithBody},
		model.KindVLAN:         {"/api/ipam/vlans/", c.IpamVlansCreateWithBody},
		model.KindDevice:       {"/api/dcim/devices/", c.DcimDevicesCreateWithBody},
		model.KindInterface:    {"/api/dcim/interfaces/", c.DcimInterfacesCreateWithBody},
		model.KindIP:           {"/api/ipam/ip-addresses/", c.IpamIpAddressesCreateWithBody},
		model.KindCable:        {"/api/dcim/cables/", c.DcimCablesCreateWithBody},
		model.KindCableBundle:  {"/api/dcim/cable-bundles/", c.DcimCableBundlesCreateWithBody},
		model.KindWirelessLink: {"/api/wireless/wireless-links/", c.WirelessWirelessLinksCreateWithBody},
	}
	updates := map[string]route[updateFn]{
		model.KindDevice:       {"/api/dcim/devices/%d/", c.DcimDevicesPartialUpdateWithBody},
		model.KindInterface:    {"/api/dcim/interfaces/%d/", c.DcimInterfacesPartialUpdateWithBody},
		model.KindIP:           {"/api/ipam/ip-addresses/%d/", c.IpamIpAddressesPartialUpdateWithBody},
		model.KindCable:        {"/api/dcim/cables/%d/", c.DcimCablesPartialUpdateWithBody},
		model.KindWirelessLink: {"/api/wireless/wireless-links/%d/", c.WirelessWirelessLinksPartialUpdateWithBody},
	}
	return creates, updates
}

// currentTags lê as tags atuais de uma interface.
func (w *writer) currentTags(ctx context.Context, id int) ([]string, error) {
	r, err := w.s.api.DcimInterfacesRetrieveWithResponse(ctx, int64(id), nil)
	if err != nil {
		return nil, err
	}
	if r.StatusCode() != http.StatusOK || r.JSON200 == nil {
		return nil, statusError(fmt.Sprintf("GET /api/dcim/interfaces/%d/", id), r.StatusCode(), r.Body)
	}
	var out []string
	for _, t := range deref(r.JSON200.Tags) {
		out = append(out, t.Slug)
	}
	return out, nil
}

// send faz a requisição e devolve o status e o corpo da resposta.
func send(r *http.Response, err error) (int, []byte, error) {
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(r.Body)
	return r.StatusCode, body, err
}

// write grava um objeto e guarda o id do que foi criado.
func (w *writer) write(ctx context.Context, g *group) error {
	if _, ok := g.fields[model.FieldInactive]; ok && g.op == model.OpUpdate && g.id > 0 {
		// O NetBox troca a lista inteira de tags: relê as atuais logo antes,
		// para não desfazer uma tag que alguém pôs durante a importação (R5).
		tags, err := w.currentTags(ctx, g.id)
		if err != nil {
			return err
		}
		w.ifTags[g.key] = tags
	}
	b, err := w.body(g, w.resolve)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if g.op == model.OpUpdate {
		id := g.id
		if id == 0 {
			var ok bool
			if id, ok = w.resolve(g.kind, g.key); !ok {
				return errRef{g.kind, g.key}
			}
		}
		rt, ok := w.updates[g.kind]
		if !ok {
			return fmt.Errorf("atualizar %s: %w", g.kind, ErrInvalidChange)
		}
		status, resp, err := send(rt.fn(ctx, int64(id), jsonContentType, bytes.NewReader(raw))) //nolint:bodyclose // send fecha o corpo
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return statusError("PATCH "+fmt.Sprintf(rt.path, id), status, resp)
		}
		return nil
	}

	rt, ok := w.creates[g.kind]
	if !ok {
		return fmt.Errorf("criar %s: %w", g.kind, ErrInvalidChange)
	}
	id, err := postCreate(ctx, rt, raw)
	if err != nil {
		return err
	}
	w.ids[model.RefKey(g.kind, g.key)] = id
	w.created[model.RefKey(g.kind, g.key)] = id
	return nil
}

// jsonContentType é o tipo dos corpos enviados ao NetBox.
const jsonContentType = "application/json"

// postCreate envia o POST de criação e devolve o id do objeto criado.
func postCreate(ctx context.Context, rt route[createFn], raw []byte) (int, error) {
	status, resp, err := send(rt.fn(ctx, jsonContentType, bytes.NewReader(raw))) //nolint:bodyclose // send fecha o corpo
	if err != nil {
		return 0, err
	}
	if status != http.StatusCreated {
		return 0, statusError("POST "+rt.path, status, resp)
	}
	var created struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID <= 0 {
		return 0, fmt.Errorf("netbox: POST %s: resposta sem id", rt.path)
	}
	return created.ID, nil
}
