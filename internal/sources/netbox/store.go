package netbox

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// Rotas: docs/apis/netbox/README.md (NetBox 4.7.4). Paginação por
// limit/offset, até 1000 por página; maxPages evita laço sem fim (R12).
const (
	pageSize = 1000
	maxPages = 1000
)

// Store lê o estado pretendido do NetBox e grava só os campos automáticos.
type Store struct {
	api    *nbapi.ClientWithResponses
	health *nbapi.ClientWithResponses // só para o Ping: não espera na fila das leituras
	log    *slog.Logger
	now    func() time.Time
}

var _ sources.IntendedStore = (*Store)(nil)

// NewStore cria o store com o token v2 (Authorization: Bearer nbt_...).
func NewStore(baseURL string, api config.API, token config.Secret, log *slog.Logger) (*Store, error) {
	auth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token.Reveal()) }
	newAPI := func(lim config.API) (*nbapi.ClientWithResponses, error) {
		hc, err := httpapi.New("netbox", baseURL, lim, auth)
		if err != nil {
			return nil, err
		}
		c, err := nbapi.NewClientWithResponses(strings.TrimRight(baseURL, "/"), nbapi.WithHTTPClient(hc))
		if err != nil {
			return nil, fmt.Errorf("netbox: %w", err)
		}
		return c, nil
	}
	c, err := newAPI(api)
	if err != nil {
		return nil, err
	}
	// O /readyz não espera na fila das leituras: cliente próprio.
	h, err := newAPI(config.API{Concurrency: 1, Timeout: api.Timeout})
	if err != nil {
		return nil, err
	}
	return &Store{api: c, health: h, log: log, now: time.Now}, nil
}

// statusError descreve uma resposta fora de 200 com o mesmo tipo de erro
// dos outros clientes (httpapi.StatusError), com o campo detail do NetBox.
func statusError(op string, code int, body []byte) error {
	method, path, _ := strings.Cut(op, " ")
	var m struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(body, &m)
	detail := m.Detail
	if detail == "" && code == http.StatusBadRequest {
		detail = fieldErrors(body)
	}
	detail = httpapi.Truncate(detail, 300)
	return &httpapi.StatusError{Tool: "netbox", Method: method, Path: path, Status: code, Message: detail}
}

// fieldErrors resume um erro de validação do NetBox ({"platform": ["..."]})
// como "campo: mensagem", só com as mensagens do NetBox, também as
// aninhadas ({"tags": [{"name": ["..."]}]} vira "tags.0.name: ..."), nunca
// o corpo inteiro (nunca logar payload de API). Corpo que não é JSON vira
// um aviso com o tamanho, para o 400 nunca chegar sem explicação.
func fieldErrors(body []byte) string {
	var v any
	if json.Unmarshal(body, &v) != nil {
		if len(bytes.TrimSpace(body)) == 0 {
			return "resposta sem corpo"
		}
		return fmt.Sprintf("resposta não é JSON (%d bytes; proxy na frente do NetBox?)", len(body))
	}
	var parts []string
	collectFieldErrors("", v, &parts)
	if len(parts) == 0 {
		return fmt.Sprintf("resposta sem mensagem de validação (%d bytes)", len(body))
	}
	return strings.Join(parts, "; ")
}

// collectFieldErrors junta as mensagens de v sob o caminho path.
func collectFieldErrors(path string, v any, parts *[]string) {
	add := func(msgs []string) {
		if len(msgs) == 0 {
			return
		}
		label := path
		if label == "" {
			label = "erro"
		}
		*parts = append(*parts, label+": "+httpapi.Truncate(strings.Join(msgs, " "), 120))
	}
	join := func(k string) string {
		if path == "" {
			return k
		}
		return path + "." + k
	}
	switch t := v.(type) {
	case string:
		add([]string{t})
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			collectFieldErrors(join(k), t[k], parts)
		}
	case []any:
		var msgs []string
		for i, x := range t {
			if s, ok := x.(string); ok {
				msgs = append(msgs, s)
				continue
			}
			collectFieldErrors(join(strconv.Itoa(i)), x, parts)
		}
		add(msgs)
	}
}

// Ping faz uma leitura autenticada leve (GET /api/status/), para o /readyz.
func (s *Store) Ping(ctx context.Context) error {
	r, err := s.health.StatusRetrieveWithResponse(ctx, nil)
	if err != nil {
		return err
	}
	if r.StatusCode() != http.StatusOK {
		return statusError("GET /api/status/", r.StatusCode(), r.Body)
	}
	return nil
}

// listPage é uma página de lista da API, já lida pelo cliente gerado.
type listPage[T any] struct {
	status  int
	body    []byte
	parsed  bool // a resposta era JSON e foi decodificada
	count   int
	results []T
}

// page monta a listPage a partir de uma resposta do cliente gerado; json200
// é nil quando a resposta não veio em JSON.
func page[T any](status int, body []byte, json200 *struct {
	Count   int
	Results []T
}) listPage[T] {
	p := listPage[T]{status: status, body: body}
	if json200 != nil {
		p.parsed, p.count, p.results = true, json200.Count, json200.Results
	}
	return p
}

// pages lê todas as páginas de uma lista. Termina pelo count, não pelo
// tamanho da página (um NetBox com MAX_PAGE_SIZE menor devolve páginas
// menores). Resposta 200 que não é JSON (página de proxy ou de login) é
// erro, nunca uma lista vazia.
func pages[T any](ctx context.Context, op string, get func(ctx context.Context, limit, offset int) (listPage[T], error)) ([]T, error) {
	var all []T
	offset := 0
	for range maxPages {
		p, err := get(ctx, pageSize, offset)
		if err != nil {
			return nil, fmt.Errorf("netbox: GET %s (offset %d): %w", op, offset, err)
		}
		if p.status != http.StatusOK {
			return nil, statusError("GET "+op, p.status, p.body)
		}
		if !p.parsed {
			return nil, fmt.Errorf("netbox: GET %s: resposta 200 fora do contrato (não é JSON)", op)
		}
		all = append(all, p.results...)
		offset += len(p.results)
		if len(p.results) == 0 || len(all) >= p.count {
			return all, nil
		}
	}
	return nil, fmt.Errorf("netbox: GET %s passou de %d páginas", op, maxPages)
}

// paginated adapta os tipos Paginated*List do cliente gerado.
func paginated[T any](count int, results []T) *struct {
	Count   int
	Results []T
} {
	return &struct {
		Count   int
		Results []T
	}{count, results}
}

// Snapshot lê devices, interfaces, cabos, IPs e VLANs do NetBox.
func (s *Store) Snapshot(ctx context.Context) (*model.Intended, error) {
	return s.SnapshotScope(ctx, sources.Scope{})
}

// SnapshotScope é o Snapshot limitado a alguns devices. A lista de devices
// vem inteira e é filtrada aqui (o escopo compara nomes sem caixa e sem
// domínio, o filtro name do NetBox não); interfaces, cabos e IPs são
// pedidos já filtrados pelos nomes exatos, sem baixar o resto (R12). As
// quatro listas seguintes não dependem umas das outras e são lidas ao mesmo
// tempo, dentro do limite de requisições do cliente (netbox.concurrency).
func (s *Store) SnapshotScope(ctx context.Context, scope sources.Scope) (*model.Intended, error) {
	out := &model.Intended{At: s.now().UTC()}

	devs, err := pages(ctx, "/api/dcim/devices/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Device], error) {
		r, err := s.api.DcimDevicesListWithResponse(ctx, &nbapi.DcimDevicesListParams{Limit: &limit, Offset: &offset})
		if err != nil {
			return listPage[nbapi.Device]{}, err
		}
		if r.JSON200 == nil {
			return page[nbapi.Device](r.StatusCode(), r.Body, nil), nil
		}
		return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
	})
	if err != nil {
		return nil, err
	}
	platform := map[string]string{}
	seenName := map[string]int{}
	for _, d := range devs {
		md, ok := device(d)
		if !ok {
			s.log.WarnContext(ctx, "device sem nome no netbox ignorado", "id", deref(d.Id))
			continue
		}
		// O Palantir identifica o device pelo nome (desenvolvimento.md, 4.4);
		// o NetBox aceita o mesmo nome em sites diferentes.
		if prev, dup := seenName[normalize.DeviceKey(md.Name)]; dup {
			s.log.WarnContext(ctx, "nome de device repetido no netbox: interfaces e cabos podem se misturar",
				"device", md.Name, "id", md.IDs.NetBox, "outro_id", prev)
		}
		seenName[normalize.DeviceKey(md.Name)] = md.IDs.NetBox
		// A platform de todos os devices, não só dos do escopo: a ponta
		// remota de um cabo também precisa do nome canônico.
		platform[md.Name] = md.Platform
		if scope.Match(md.Name, md.MgmtIP) {
			out.Devices = append(out.Devices, md)
		}
	}
	// Filtro por device nas listas grandes; nil = sem filtro.
	var only *[]string
	var onlyPtrs *[]*string
	if !scope.All() {
		names := make([]string, 0, len(out.Devices))
		ptrs := make([]*string, 0, len(out.Devices))
		for i := range out.Devices {
			names = append(names, out.Devices[i].Name)
			ptrs = append(ptrs, &out.Devices[i].Name)
		}
		if len(names) == 0 {
			sortIntended(out)
			return out, nil
		}
		only, onlyPtrs = &names, &ptrs
	}

	var (
		wg                           sync.WaitGroup
		ifs                          []nbapi.Interface
		cables                       []nbapi.Cable
		wireless                     []nbapi.WirelessLink
		errWL                        error
		ips                          []nbapi.IPAddress
		vlans                        []nbapi.VLAN
		groups                       []nbapi.VLANGroup
		errIfs, errCab, errIP, errVL error
		errVG                        error
	)
	wg.Go(func() {
		ifs, errIfs = pages(ctx, "/api/dcim/interfaces/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Interface], error) {
			r, err := s.api.DcimInterfacesListWithResponse(ctx, &nbapi.DcimInterfacesListParams{Limit: &limit, Offset: &offset, Device: onlyPtrs})
			if err != nil {
				return listPage[nbapi.Interface]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.Interface](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	wg.Go(func() {
		cables, errCab = pages(ctx, "/api/dcim/cables/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Cable], error) {
			r, err := s.api.DcimCablesListWithResponse(ctx, &nbapi.DcimCablesListParams{Limit: &limit, Offset: &offset, Device: only})
			if err != nil {
				return listPage[nbapi.Cable]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.Cable](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	// Wireless links (M4.7): poucos, vêm inteiros; os de fora do escopo
	// são descartados abaixo.
	wg.Go(func() {
		wireless, errWL = pages(ctx, "/api/wireless/wireless-links/", func(ctx context.Context, limit, offset int) (listPage[nbapi.WirelessLink], error) {
			r, err := s.api.WirelessWirelessLinksListWithResponse(ctx, &nbapi.WirelessWirelessLinksListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.WirelessLink]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.WirelessLink](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	wg.Go(func() {
		ips, errIP = pages(ctx, "/api/ipam/ip-addresses/", func(ctx context.Context, limit, offset int) (listPage[nbapi.IPAddress], error) {
			r, err := s.api.IpamIpAddressesListWithResponse(ctx, &nbapi.IpamIpAddressesListParams{Limit: &limit, Offset: &offset, Device: only})
			if err != nil {
				return listPage[nbapi.IPAddress]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.IPAddress](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	// VLANs são globais (não pertencem a um device): vêm inteiras.
	wg.Go(func() {
		vlans, errVL = pages(ctx, "/api/ipam/vlans/", func(ctx context.Context, limit, offset int) (listPage[nbapi.VLAN], error) {
			r, err := s.api.IpamVlansListWithResponse(ctx, &nbapi.IpamVlansListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.VLAN]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.VLAN](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	// Grupos de VLAN: só para saber se a VLAN está restrita a um escopo.
	wg.Go(func() {
		groups, errVG = pages(ctx, "/api/ipam/vlan-groups/", func(ctx context.Context, limit, offset int) (listPage[nbapi.VLANGroup], error) {
			r, err := s.api.IpamVlanGroupsListWithResponse(ctx, &nbapi.IpamVlanGroupsListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.VLANGroup]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.VLANGroup](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	wg.Wait()
	if optionalMissing(errWL) {
		s.log.WarnContext(ctx, "netbox: sem acesso aos wireless links; o ciclo segue sem eles (dê permissão de leitura e escrita a wireless link ao token)", "erro", errWL.Error())
		out.Unreadable = append(out.Unreadable, UnreadableWireless)
		errWL = nil
	}
	if err := errors.Join(errIfs, errCab, errWL, errIP, errVL, errVG); err != nil {
		return nil, err
	}

	for _, i := range ifs {
		if mi, ok := iface(i, platform); ok {
			out.Interfaces = append(out.Interfaces, mi)
		}
	}
	for _, c := range cables {
		out.Links = append(out.Links, cableLinks(c, platform)...)
	}
	inScope := func(dev string) bool { return only == nil || slices.Contains(*only, dev) }
	for _, wl := range wireless {
		if l, ok := wirelessLink(wl, platform); ok && (inScope(l.A.Device) || inScope(l.B.Device)) {
			out.Links = append(out.Links, l)
		}
	}
	for _, ip := range ips {
		mi, ok := ipAddr(ip, platform)
		switch {
		case !ok:
		case mi.Device == "":
			out.UnassignedIPs = append(out.UnassignedIPs, mi)
		default:
			out.IPs = append(out.IPs, mi)
		}
	}
	// VLAN com site, ou num grupo com escopo (site, região, cluster...), só
	// vale para aquele escopo; grupo sem escopo é como global.
	scopedGroup := map[int64]bool{}
	for _, g := range groups {
		scopedGroup[deref(g.Id)] = deref(g.ScopeType) != ""
	}
	for _, v := range vlans {
		if vid, ok := sources.VLANID(int64(v.Vid)); ok {
			scoped := vlanScoped(v, scopedGroup)
			out.VLANs = append(out.VLANs, model.VLAN{ID: vid, Name: v.Name, Origin: model.OriginNetBox,
				NetBoxID: int(deref(v.Id)), Scoped: scoped})
		}
	}
	sortIntended(out)
	return out, nil
}

// vlanScoped diz se a VLAN só vale num escopo: tem site, ou está num grupo
// com escopo.
func vlanScoped(v nbapi.VLAN, scopedGroup map[int64]bool) bool {
	return v.Site != nil || v.Group != nil && scopedGroup[deref(v.Group.Id)]
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func device(d nbapi.Device) (model.Device, bool) {
	name := strings.TrimSpace(deref(d.Name))
	if name == "" {
		return model.Device{}, false
	}
	md := model.Device{
		Name:   name,
		Site:   d.Site.Name,
		Role:   d.Role.Name,
		Serial: deref(d.Serial),
		Model:  d.DeviceType.Model,
		Origin: model.OriginNetBox,
		// Descrição: campo do portal num device do cadastro (ADR 0010).
		Description: strings.TrimSpace(deref(d.Description)),
		IDs:         model.ExternalIDs{NetBox: int(deref(d.Id))},
	}
	md.Vendor = d.DeviceType.Manufacturer.Name
	if d.Platform != nil {
		md.Platform = d.Platform.Slug
	}
	// IP de gerência: o primário IPv4; senão o IPv6; senão o primário geral.
	for _, ip := range []*nbapi.BriefIPAddress{d.PrimaryIp4, d.PrimaryIp6, d.PrimaryIp} {
		if ip == nil {
			continue
		}
		if p, err := netip.ParsePrefix(ip.Address); err == nil {
			md.MgmtIP = p.Addr().Unmap()
			break
		}
	}
	if d.Status != nil && d.Status.Value != nil {
		md.Status = string(*d.Status.Value)
	}
	if d.Tags != nil {
		for _, t := range *d.Tags {
			md.Tags = append(md.Tags, t.Slug)
		}
		slices.Sort(md.Tags)
	}
	cf := deref(d.CustomFields)
	md.CredentialProfile = cfString(cf["credential_profile"])
	md.Version = cfString(cf[model.CustomFieldFirmware])
	md.Collect = cfString(cf["palantir_collect"])
	md.IDs.LibreNMS = cfInt(cf["librenms_id"])
	if a, err := netip.ParseAddr(cfString(cf["netdisco_ip"])); err == nil {
		md.IDs.NetdiscoIP = a.Unmap()
	}
	return md, true
}

// cfString lê um custom field de texto, número ou seleção (o NetBox devolve
// seleção como {"value": ..., "label": ...}).
func cfString(v any) string {
	switch x := v.(type) {
	case map[string]any:
		return cfString(x["value"])
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func cfInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

var netboxMode = map[string]model.PortMode{
	"access":     model.ModeAccess,
	"tagged":     model.ModeTagged,
	"tagged-all": model.ModeTaggedAll,
}

func iface(i nbapi.Interface, platform map[string]string) (model.Interface, bool) {
	dev := strings.TrimSpace(deref(i.Device.Name))
	if dev == "" || i.Name == "" {
		return model.Interface{}, false
	}
	p := platform[dev]
	mi := model.Interface{
		Device:      dev,
		Name:        normalize.CanonicalIfName(p, i.Name),
		Type:        string(deref(i.Type.Value)),
		Description: deref(i.Description),
		AdminUp:     i.Enabled,
		SpeedMbps:   deref(i.Speed) / 1000, // NetBox guarda em kbps
		MTU:         deref(i.Mtu),
		Origin:      model.OriginNetBox,
		NetBoxID:    int(deref(i.Id)),
		Cabled:      i.Cable != nil,
	}
	if i.Tags != nil {
		for _, t := range *i.Tags {
			mi.Tags = append(mi.Tags, t.Slug)
		}
		slices.Sort(mi.Tags)
	}
	if i.PrimaryMacAddress != nil {
		mi.MAC = strings.ToLower(i.PrimaryMacAddress.MacAddress)
	}
	if i.Mode != nil && i.Mode.Value != nil {
		mi.Mode = netboxMode[string(*i.Mode.Value)]
	}
	if i.UntaggedVlan != nil {
		if vid, ok := sources.VLANID(int64(i.UntaggedVlan.Vid)); ok {
			mi.NativeVLAN = &vid
		}
	}
	if i.TaggedVlans != nil {
		for _, v := range *i.TaggedVlans {
			if vid, ok := sources.VLANID(int64(v.Vid)); ok {
				mi.TaggedVLANs = append(mi.TaggedVLANs, vid)
			}
		}
		slices.Sort(mi.TaggedVLANs)
	}
	if i.Lag != nil {
		mi.Parent = normalize.CanonicalIfName(p, i.Lag.Name)
		mi.ParentLAG = true
	} else if i.Parent != nil {
		mi.Parent = normalize.CanonicalIfName(p, i.Parent.Name)
	}
	return mi, true
}

// termination extrai device e interface de uma terminação de cabo.
func termination(t nbapi.GenericObject, platform map[string]string) (model.IfRef, bool) {
	if t.ObjectType != "dcim.interface" {
		return model.IfRef{}, false
	}
	obj, _ := t.Object.(map[string]any)
	name, _ := obj["name"].(string)
	devObj, _ := obj["device"].(map[string]any)
	dev, _ := devObj["name"].(string)
	if dev == "" || name == "" {
		return model.IfRef{}, false
	}
	return model.IfRef{Device: dev, Interface: normalize.CanonicalIfName(platform[dev], name)}, true
}

// cableLinks converte um cabo em enlaces entre interfaces. Cabos com várias
// terminações de cada lado são pareados pela posição.
func cableLinks(c nbapi.Cable, platform map[string]string) []model.Link {
	// Instalado é enlace esperado; em desativação (retirado pelo Palantir
	// ou por alguém, M4.7) entra com o status, para voltar se reaparecer.
	// Planejado não é enlace: só ocupa a porta (Interface.Cabled).
	status := model.LinkConnected
	if c.Status != nil && c.Status.Value != nil {
		status = string(*c.Status.Value)
	}
	if status != model.LinkConnected && status != model.LinkDecommissioning {
		return nil
	}
	bundle := ""
	if c.Bundle != nil {
		bundle = c.Bundle.Name
	}
	as, bs := deref(c.ATerminations), deref(c.BTerminations)
	source := model.LinkSource(cfString(deref(c.CustomFields)[model.FieldLinkSource]))
	var out []model.Link
	for k := range min(len(as), len(bs)) {
		a, okA := termination(as[k], platform)
		b, okB := termination(bs[k], platform)
		if okA && okB {
			out = append(out, model.Link{A: a, B: b, Source: source, BothSides: true, Origins: []model.Origin{model.OriginNetBox},
				NetBoxID: int(deref(c.Id)), Status: status, Bundle: bundle})
		}
	}
	return out
}

// Listas opcionais (model.Intended.Unreadable).
const (
	UnreadableWireless = model.UnreadableWireless
	UnreadableBundles  = model.UnreadableBundles
)

// optionalMissing: a lista opcional não existe ou o token não pode lê-la
// (403/404). Outro erro (rede, 500) continua derrubando a leitura.
func optionalMissing(err error) bool {
	var se *httpapi.StatusError
	return errors.As(err, &se) && (se.Status == http.StatusForbidden || se.Status == http.StatusNotFound)
}

// wirelessLink converte um wireless link entre interfaces de devices
// (M4.7). Planejado não é enlace.
func wirelessLink(w nbapi.WirelessLink, platform map[string]string) (model.Link, bool) {
	status := model.LinkConnected
	if w.Status != nil && w.Status.Value != nil {
		status = string(*w.Status.Value)
	}
	if status != model.LinkConnected && status != model.LinkDecommissioning {
		return model.Link{}, false
	}
	end := func(i nbapi.BriefInterface) (model.IfRef, bool) {
		dev := deref(i.Device.Name)
		if dev == "" || i.Name == "" {
			return model.IfRef{}, false
		}
		return model.IfRef{Device: dev, Interface: normalize.CanonicalIfName(platform[dev], i.Name)}, true
	}
	a, okA := end(w.InterfaceA)
	b, okB := end(w.InterfaceB)
	if !okA || !okB {
		return model.Link{}, false
	}
	return model.Link{A: a, B: b, BothSides: true, Origins: []model.Origin{model.OriginNetBox},
		NetBoxID: int(deref(w.Id)), Status: status, Wireless: true}, true
}

func ipAddr(ip nbapi.IPAddress, platform map[string]string) (model.IPAddr, bool) {
	p, err := netip.ParsePrefix(ip.Address)
	if err != nil {
		return model.IPAddr{}, false
	}
	out := model.IPAddr{Address: p, Origin: model.OriginNetBox, NetBoxID: int(deref(ip.Id))}
	if ip.Vrf != nil {
		out.VRF = ip.Vrf.Name
	}
	if t := deref(ip.AssignedObjectType); t != "" && t != "dcim.interface" {
		out.AssignedTo = t
	}
	if deref(ip.AssignedObjectType) == "dcim.interface" {
		obj, _ := ip.AssignedObject.(map[string]any)
		name, _ := obj["name"].(string)
		devObj, _ := obj["device"].(map[string]any)
		dev, _ := devObj["name"].(string)
		out.Device, out.Interface = dev, normalize.CanonicalIfName(platform[dev], name)
	}
	// IP sem device (livre, de VM ou de FHRP): fora da visão de rede, mas
	// a importação precisa saber que o endereço já existe.
	return out, true
}

func sortIntended(o *model.Intended) {
	slices.SortFunc(o.Devices, func(a, b model.Device) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(o.Interfaces, func(a, b model.Interface) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Name, b.Name))
	})
	slices.SortFunc(o.Links, func(a, b model.Link) int {
		return cmp.Or(cmp.Compare(a.A.Device, b.A.Device), cmp.Compare(a.A.Interface, b.A.Interface),
			cmp.Compare(a.B.Device, b.B.Device), cmp.Compare(a.B.Interface, b.B.Interface))
	})
	slices.SortFunc(o.VLANs, func(a, b model.VLAN) int { return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Name, b.Name)) })
	slices.SortFunc(o.IPs, func(a, b model.IPAddr) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Address.String(), b.Address.String()))
	})
}
