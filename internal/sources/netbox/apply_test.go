package netbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// writeNetBox aceita POST e PATCH, dá ids crescentes ao que é criado e
// registra cada requisição na ordem. fail recusa as requisições cujo corpo
// ou caminho contém o texto.
type writeNetBox struct {
	t      *testing.T
	mu     sync.Mutex
	nextID int
	reqs   []request
	fail   string
	// tags são as tags atuais de cada interface (GET /api/dcim/interfaces/{id}/).
	tags map[string][]string
	gets int
}

type request struct {
	method, path string
	body         map[string]any
}

func (f *writeNetBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		f.mu.Lock()
		f.gets++
		tags := f.tags[r.URL.Path]
		f.mu.Unlock()
		var nested []map[string]any
		for _, t := range tags {
			nested = append(nested, map[string]any{"name": t, "slug": t})
		}
		w.Header().Set("Content-Type", "application/json")
		b, _ := json.Marshal(map[string]any{"id": 1, "name": "x", "tags": nested})
		_, _ = w.Write(b)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.reqs = append(f.reqs, request{r.Method, r.URL.Path, body})
	f.nextID++
	id := 1000 + f.nextID
	f.mu.Unlock()
	if f.fail != "" && (strings.Contains(string(raw), f.fail) || strings.Contains(r.URL.Path, f.fail)) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail": "recusado pelo fake"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodPost:
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"id": %d}`, id)
	case http.MethodPatch:
		_, _ = w.Write([]byte(`{"id": 1}`))
	default:
		f.t.Errorf("método inesperado: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *writeNetBox) find(method, path string) []request {
	var out []request
	for _, r := range f.reqs {
		if r.method == method && r.path == path {
			out = append(out, r)
		}
	}
	return out
}

func cs(kind string, op model.Op, key string, id int, kv ...string) []model.Change {
	var out []model.Change
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, model.Change{Kind: kind, Op: op, Key: key, ObjectID: id, Field: kv[i], To: kv[i+1]})
	}
	return out
}

// importPlan cria um device novo com tudo e atualiza um existente.
func importPlan() model.Plan {
	var ch []model.Change
	add := func(c []model.Change) { ch = append(ch, c...) }
	// Fora de ordem de propósito: a gravação ordena por dependência.
	add(cs(model.KindCable, model.OpCreate, "RB|sfp1~SW|xe1", 0, "a", "RB|sfp1", "b", "SW|xe1", "link_source", "lldp", "tags", model.TagImported))
	add(cs(model.KindDevice, model.OpUpdate, "RB", 0, "primary_ip", "192.0.2.1/24"))
	add(cs(model.KindIP, model.OpCreate, "192.0.2.1/24", 0, "address", "192.0.2.1/24", "interface", "RB|ether1", "status", "active"))
	add(cs(model.KindInterface, model.OpCreate, "RB|ether1", 0, "device", "RB", "name", "ether1", "type", "1000base-t", "lag", "RB|bond1",
		"enabled", "true", "mtu", "1500", "speed", "1000"))
	add(cs(model.KindInterface, model.OpCreate, "RB|bond1", 0, "device", "RB", "name", "bond1", "type", "lag"))
	add(cs(model.KindInterface, model.OpCreate, "RB|sfp1", 0, "device", "RB", "name", "sfp1", "type", "1000base-x-sfp",
		"mode", "tagged", "untagged_vlan", "1", "tagged_vlans", "100,200", "tags", model.TagImported+","+model.TagInactivePort))
	add(cs(model.KindDevice, model.OpCreate, "RB", 0, "name", "RB", "site", "pop-centro", "role", "rb", "device_type", "mikrotik-ccr",
		"platform", "routeros-v7", "serial", "SN1", "firmware", "7.12", "librenms_id", "10", "netdisco_ip", "192.0.2.1", "tags", model.TagImported))
	add(cs(model.KindVLAN, model.OpCreate, "200", 0, "vid", "200", "name", "clientes"))
	add(cs(model.KindDeviceType, model.OpCreate, "mikrotik-ccr", 0, "name", "CCR", "manufacturer", "mikrotik"))
	add(cs(model.KindManufacturer, model.OpCreate, "mikrotik", 0, "name", "MikroTik"))
	add(cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "enabled", "false", "tagged_vlans", "100", "porta_inativa", "true", "untagged_vlan", ""))
	add(cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "SN3", "firmware", "V200"))
	return model.Plan{
		Changes: ch,
		Refs: map[string]int{
			"site:pop-centro": 1, "role:rb": 2, "platform:routeros-v7": 3, "tag:" + model.TagImported: 4, "tag:" + model.TagInactivePort: 5,
			"tag:uplink-critico": 6, "vlan:1": 11, "vlan:100": 12, "device:SW": 7, "interface:SW|xe1": 70,
		},
		IfTags: map[string][]string{"SW|xe1": {"uplink-critico", model.TagInactivePort}},
	}
}

func TestR2_DryRunNaoChamaAPI(t *testing.T) {
	f := &writeNetBox{t: t}
	res, err := newStore(t, f).Apply(context.Background(), importPlan(), model.DryRun)
	require.NoError(t, err)
	assert.Equal(t, model.DryRun, res.Mode)
	assert.Len(t, res.Planned, len(importPlan().Changes))
	assert.Empty(t, res.Applied)
	assert.Empty(t, f.reqs, "dry-run não faz nenhuma requisição")
}

func TestApplyCriaEmOrdemComReferencias(t *testing.T) {
	f := &writeNetBox{t: t, tags: map[string][]string{"/api/dcim/interfaces/70/": {"uplink-critico", model.TagInactivePort}}}
	res, err := newStore(t, f).Apply(context.Background(), importPlan(), model.Apply)
	require.NoError(t, err)
	assert.Len(t, res.Applied, len(importPlan().Changes))
	assert.Empty(t, res.Failed)
	assert.Equal(t, 1004, res.Created["device:RB"])
	assert.Len(t, res.Created, 9, "manufacturer, device type, VLAN, device, 3 interfaces, IP e cabo")

	var order []string
	for _, r := range f.reqs {
		order = append(order, r.method+" "+r.path)
	}
	assert.Equal(t, []string{
		"POST /api/dcim/manufacturers/",
		"POST /api/dcim/device-types/",
		"POST /api/ipam/vlans/",
		"POST /api/dcim/devices/",
		"POST /api/dcim/interfaces/", // bond1 (pai) antes da membro
		"POST /api/dcim/interfaces/", // sfp1
		"POST /api/dcim/interfaces/", // ether1, membro do LAG
		"PATCH /api/dcim/interfaces/70/",
		"POST /api/ipam/ip-addresses/",
		"PATCH /api/dcim/devices/1004/", // primário do device criado
		"PATCH /api/dcim/devices/7/",
		"POST /api/dcim/cables/",
	}, order)

	mfr, dt, vlan, dev := f.reqs[0], f.reqs[1], f.reqs[2], f.reqs[3]
	assert.Equal(t, map[string]any{"name": "MikroTik", "slug": "mikrotik"}, mfr.body)
	assert.Equal(t, map[string]any{"model": "CCR", "slug": "mikrotik-ccr", "manufacturer": float64(1001)}, dt.body)
	assert.Equal(t, map[string]any{"vid": float64(200), "name": "clientes", "status": "active"}, vlan.body)
	assert.Equal(t, map[string]any{
		"name": "RB", "site": float64(1), "role": float64(2), "device_type": float64(1002), "platform": float64(3),
		"serial": "SN1", "status": "active", "tags": []any{float64(4)},
		"custom_fields": map[string]any{"firmware_version": "7.12", "librenms_id": float64(10), "netdisco_ip": "192.0.2.1"},
	}, dev.body)

	bond, sfp, ether := f.reqs[4].body, f.reqs[5].body, f.reqs[6].body
	assert.Equal(t, "bond1", bond["name"])
	assert.Equal(t, float64(1004), bond["device"])
	assert.Equal(t, map[string]any{
		"device": float64(1004), "name": "sfp1", "type": "1000base-x-sfp", "mode": "tagged",
		"untagged_vlan": float64(11), "tagged_vlans": []any{float64(12), float64(1003)}, "tags": []any{float64(4), float64(5)},
	}, sfp)
	assert.Equal(t, float64(1005), ether["lag"])
	assert.Equal(t, float64(1000000), ether["speed"], "Mbps vira kbps")
	assert.Equal(t, true, ether["enabled"])

	// Porta existente: VLAN retirada, nativa limpa com null e tags atuais
	// mantidas, com porta-inativa uma vez só.
	assert.Equal(t, map[string]any{"enabled": false, "tagged_vlans": []any{float64(12)}, "untagged_vlan": nil,
		"tags": []any{float64(5), float64(6)}}, f.reqs[7].body)

	ip := f.reqs[8].body
	assert.Equal(t, "dcim.interface", ip["assigned_object_type"])
	assert.Equal(t, float64(1007), ip["assigned_object_id"])
	assert.Equal(t, map[string]any{"primary_ip4": float64(1009)}, f.reqs[9].body) // o IP foi a 9ª requisição
	assert.Equal(t, map[string]any{"serial": "SN3", "custom_fields": map[string]any{"firmware_version": "V200"}}, f.reqs[10].body)

	cab := f.reqs[11].body
	assert.Equal(t, []any{map[string]any{"object_type": "dcim.interface", "object_id": float64(1006)}}, cab["a_terminations"])
	assert.Equal(t, []any{map[string]any{"object_type": "dcim.interface", "object_id": float64(70)}}, cab["b_terminations"])
	assert.Equal(t, "connected", cab["status"])
	assert.Equal(t, map[string]any{"link_source": "lldp"}, cab["custom_fields"])
}

func TestR5_ApplyRecusaCampoProtegido(t *testing.T) {
	for _, field := range model.ProtectedFields {
		f := &writeNetBox{t: t}
		plan := importPlan()
		plan.Changes = append(plan.Changes, model.Change{Kind: model.KindDevice, Op: model.OpUpdate, Key: "SW", ObjectID: 7, Field: field, To: "x"})
		_, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
		require.ErrorIs(t, err, ErrProtectedField, field)
		assert.Empty(t, f.reqs, "nada é gravado se uma mudança for recusada (%s)", field)
	}
}

func TestR5_CampoDoPortalGravaNoDevice(t *testing.T) {
	f := &writeNetBox{t: t}
	portal := func(field, to string) model.Change {
		return model.Change{Kind: model.KindDevice, Op: model.OpUpdate, Key: "SW", ObjectID: 7, Field: field, To: to,
			Origin: model.OriginPortal, Reason: "campo do portal"}
	}
	plan := model.Plan{
		Refs: map[string]int{model.RefKey(model.FieldSite, "pop-norte"): 3, model.RefKey(model.FieldRole, "switch"): 4,
			model.RefKey(model.KindTag, model.TagMonitor): 8, model.RefKey(model.KindTag, model.TagImported): 9},
		Changes: []model.Change{portal(model.FieldName, "SW-NORTE"), portal(model.FieldSite, "pop-norte"),
			portal(model.FieldRole, "switch"), portal(model.FieldTags, model.TagImported+","+model.TagMonitor),
			portal(model.FieldStatus, "active")},
	}
	_, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	require.Len(t, f.reqs, 1)
	assert.Equal(t, map[string]any{"name": "SW-NORTE", "site": float64(3), "role": float64(4), "status": "active",
		"tags": []any{float64(8), float64(9)}}, f.reqs[0].body)

	// A mesma mudança fora do portal continua recusada (R5).
	f = &writeNetBox{t: t}
	plan.Changes[0].Origin = model.OriginNetdisco
	_, err = newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.ErrorIs(t, err, ErrProtectedField)
	assert.Empty(t, f.reqs)
}

func TestR11_FalhaNumDeviceNaoParaImportacao(t *testing.T) {
	f := &writeNetBox{t: t, fail: `"name":"RB"`}
	res, err := newStore(t, f).Apply(context.Background(), importPlan(), model.Apply)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "não gravadas")
	failed := map[string]string{}
	for _, c := range res.Failed {
		failed[c.Kind+" "+string(c.Op)+" "+c.Key] = c.Error
	}
	assert.Contains(t, failed["device create RB"], "HTTP 400")
	assert.Contains(t, failed["interface create RB|ether1"], "referência não resolvida")
	assert.Contains(t, failed["cable create RB|sfp1~SW|xe1"], "referência não resolvida")
	assert.Contains(t, failed["device update RB"], "referência não resolvida")
	// O device existente foi gravado mesmo assim.
	assert.Len(t, f.find(http.MethodPatch, "/api/dcim/devices/7/"), 1)
	assert.Len(t, f.find(http.MethodPatch, "/api/dcim/interfaces/70/"), 1)
}

func TestApplyValidaValores(t *testing.T) {
	bad := [][]model.Change{
		cs(model.KindDevice, model.OpUpdate, "SW", 7, "librenms_id", "abc"),
		cs(model.KindDevice, model.OpUpdate, "SW", 7, "netdisco_ip", "não-é-ip"),
		cs(model.KindDevice, model.OpUpdate, "SW", 7, "last_seen", "ontem"),
		cs(model.KindDevice, model.OpUpdate, "SW", 7, "primary_ip", "x"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "mode", "hybrid"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "enabled", "talvez"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "mtu", "0"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "speed", "rápido"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "tagged_vlans", "1,x"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "porta_inativa", "sim"),
		cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "cor", "azul"),
		cs(model.KindVLAN, model.OpCreate, "5000", 0, "vid", "5000"),
		cs(model.KindIP, model.OpCreate, "x", 0, "address", "x"),
		cs("rack", model.OpCreate, "x", 0, "name", "x"),
		{{Kind: model.KindDevice, Op: "delete", Key: "SW", ObjectID: 7, Field: "serial"}},
		append(cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A"), cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "B")...),
	}
	for _, c := range bad {
		f := &writeNetBox{t: t}
		_, err := newStore(t, f).Apply(context.Background(), model.Plan{Changes: c, Refs: importPlan().Refs}, model.Apply)
		require.Error(t, err, "%+v", c)
		assert.Empty(t, f.reqs, "%+v", c)
	}
	_, err := newStore(t, &writeNetBox{t: t}).Apply(context.Background(), importPlan(), model.Mode("talvez"))
	require.Error(t, err)
}

func TestApplyNaoApagaSerialELimpaComNull(t *testing.T) {
	f := &writeNetBox{t: t}
	plan := model.Plan{Changes: append(
		cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", " ", "firmware", "", "netdisco_ip", "", "librenms_id", ""),
		cs(model.KindDevice, model.OpUpdate, "OUTRO", 8, "serial", "", "last_seen", "2026-11-10T09:00:00-03:00")...)}
	res, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err, "serial vazio não trava as outras mudanças")
	assert.Len(t, res.Applied, 3)
	require.Len(t, f.reqs, 2)
	assert.Equal(t, map[string]any{"custom_fields": map[string]any{"last_seen": "2026-11-10T12:00:00Z"}}, f.find(http.MethodPatch, "/api/dcim/devices/8/")[0].body)
	assert.Equal(t, map[string]any{"custom_fields": map[string]any{"netdisco_ip": nil, "librenms_id": nil}}, f.find(http.MethodPatch, "/api/dcim/devices/7/")[0].body)
}

func TestApplyMudancaRepetidaContaUmaVez(t *testing.T) {
	c := cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A")
	res, err := newStore(t, &writeNetBox{t: t}).Apply(context.Background(), model.Plan{Changes: append(c, c...)}, model.Apply)
	require.NoError(t, err)
	assert.Len(t, res.Applied, 1)
}

func TestR3_ApplyDuasVezesEnviaOMesmoPatch(t *testing.T) {
	plan := model.Plan{Changes: cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A", "firmware", "V1"),
		Refs: map[string]int{}}
	f1, f2 := &writeNetBox{t: t}, &writeNetBox{t: t}
	_, err := newStore(t, f1).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	_, err = newStore(t, f2).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, f1.reqs, f2.reqs)
}

func TestR4_ApplyNuncaApagaNemSubstitui(t *testing.T) {
	f := &writeNetBox{t: t}
	_, err := newStore(t, f).Apply(context.Background(), importPlan(), model.Apply)
	require.NoError(t, err)
	require.NotEmpty(t, f.reqs)
	for _, r := range f.reqs {
		assert.Contains(t, []string{http.MethodPost, http.MethodPatch}, r.method, "nunca DELETE nem PUT")
	}
}

// TestR4_ClienteSoApagaDevice: o cliente gerado não tem rota de
// substituição e a única de exclusão é a do device, para a exclusão pelo
// portal (ADR 0010; filtro em nbapi/oapi-codegen.yaml).
func TestR4_ClienteSoApagaDevice(t *testing.T) {
	src, err := os.ReadFile("nbapi/client.gen.go")
	require.NoError(t, err)
	assert.NotContains(t, string(src), `"PUT"`)
	destroy := regexp.MustCompile(`func \(c \*Client\) (\w+Destroy)\(`).FindAllStringSubmatch(string(src), -1)
	var routes []string
	for _, m := range destroy {
		routes = append(routes, m[1])
	}
	assert.Equal(t, []string{"DcimDevicesDestroy"}, routes)
	assert.Equal(t, 1, strings.Count(string(src), "http.MethodDelete"), "só a requisição da exclusão do device")
}

func TestApplyRespostaSemIDEFalha(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	plan := model.Plan{Changes: cs(model.KindManufacturer, model.OpCreate, "x", 0, "name", "X")}
	res, err := newStore(t, h).Apply(context.Background(), plan, model.Apply)
	require.Error(t, err)
	require.Len(t, res.Failed, 1)
	assert.Contains(t, res.Failed[0].Error, "resposta sem id")
}

func TestApplyCriaCadastroBase(t *testing.T) {
	f := &writeNetBox{t: t}
	var ch []model.Change
	ch = append(ch, cs(model.KindTag, model.OpCreate, "porta-inativa", 0, "name", "porta-inativa", "color", "ff9800")...)
	ch = append(ch, cs(model.KindPlatform, model.OpCreate, "huawei-vrp", 0, "name", "huawei-vrp", "manufacturer", "huawei")...)
	plan := model.Plan{Changes: ch, Refs: map[string]int{"manufacturer:huawei": 9}}
	_, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": "huawei-vrp", "slug": "huawei-vrp", "manufacturer": float64(9)},
		f.find(http.MethodPost, "/api/dcim/platforms/")[0].body)
	assert.Equal(t, map[string]any{"name": "porta-inativa", "slug": "porta-inativa", "color": "ff9800"},
		f.find(http.MethodPost, "/api/extras/tags/")[0].body)

	// IPv6 primário e IP reatribuído.
	f6 := &writeNetBox{t: t}
	plan = model.Plan{Changes: append(cs(model.KindDevice, model.OpUpdate, "SW", 7, "primary_ip", "2001:db8::1/64"),
		cs(model.KindIP, model.OpUpdate, "2001:db8::1/64", 90, "interface", "SW|xe1", "address", "2001:db8::1/64")...),
		Refs: map[string]int{"ip:2001:db8::1/64": 90, "interface:SW|xe1": 70}}
	_, err = newStore(t, f6).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"primary_ip6": float64(90)}, f6.find(http.MethodPatch, "/api/dcim/devices/7/")[0].body)
	assert.Equal(t, map[string]any{"address": "2001:db8::1/64", "assigned_object_type": "dcim.interface", "assigned_object_id": float64(70)},
		f6.find(http.MethodPatch, "/api/ipam/ip-addresses/90/")[0].body)
}

func TestSnapshotForImportLeCadastroBase(t *testing.T) {
	in, err := newStore(t, &fakeNetBox{t: t}).SnapshotForImport(context.Background())
	require.NoError(t, err)
	assert.Len(t, in.Devices, 4)
	c := in.Catalog
	assert.Equal(t, []model.CatalogItem{{ID: 1, Slug: "pop-centro", Name: "POP-CENTRO"}}, c.Sites)
	assert.Len(t, c.Roles, 3)
	assert.Equal(t, "huawei", c.Manufacturers[0].Slug, "ordenado por slug")
	assert.Equal(t, model.CatalogItem{ID: 1, Slug: "rb-exemplo", Name: "RB Exemplo", Parent: "mikrotik"}, c.DeviceTypes[0])
	assert.Len(t, c.Platforms, 2)
	assert.Equal(t, "porta-inativa", c.Tags[1].Slug)

	_, err = newStore(t, http.NotFoundHandler()).SnapshotForImport(context.Background())
	require.Error(t, err)
}

func TestIPSemDeviceVaiParaUnassigned(t *testing.T) {
	vm := nbapi.IPAddress{Id: new(int64(5)), Address: "10.0.0.1/24", AssignedObjectType: new("virtualization.vminterface")}
	ip, ok := ipAddr(vm, nil)
	require.True(t, ok)
	assert.Empty(t, ip.Device)
	assert.Equal(t, "virtualization.vminterface", ip.AssignedTo)
	free, ok := ipAddr(nbapi.IPAddress{Id: new(int64(6)), Address: "10.0.0.2/24"}, nil)
	require.True(t, ok)
	assert.Empty(t, free.AssignedTo)
	_, ok = ipAddr(nbapi.IPAddress{Address: "inválido"}, nil)
	assert.False(t, ok)
}

func TestApplyErroDeValidacaoMostraOCampo(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"platform": ["A platform só aceita device types da ZTE."]}`))
	})
	plan := model.Plan{Changes: cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A")}
	res, err := newStore(t, h).Apply(context.Background(), plan, model.Apply)
	require.Error(t, err)
	require.Len(t, res.Failed, 1)
	assert.Contains(t, res.Failed[0].Error, "platform")
	assert.Contains(t, res.Failed[0].Error, "ZTE")
}

func TestApplyPrimarioSemIPNaoDerrubaODevice(t *testing.T) {
	f := &writeNetBox{t: t}
	plan := model.Plan{Changes: cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A", "primary_ip", "192.0.2.9/24")}
	res, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.Error(t, err)
	require.Len(t, res.Failed, 1)
	assert.Equal(t, model.FieldPrimaryIP, res.Failed[0].Field)
	assert.Equal(t, map[string]any{"serial": "A"}, f.find(http.MethodPatch, "/api/dcim/devices/7/")[0].body)
}

func TestApplyPaiAntesDoFilhoPelaProfundidade(t *testing.T) {
	f := &writeNetBox{t: t}
	var ch []model.Change
	ch = append(ch, cs(model.KindInterface, model.OpCreate, "R|a-vlan10", 0, "device", "R", "name", "a-vlan10", "type", "virtual", "parent", "R|sfp1")...)
	ch = append(ch, cs(model.KindInterface, model.OpCreate, "R|sfp1", 0, "device", "R", "name", "sfp1", "type", "1000base-x-sfp", "lag", "R|bond1")...)
	ch = append(ch, cs(model.KindInterface, model.OpCreate, "R|bond1", 0, "device", "R", "name", "bond1", "type", "lag")...)
	_, err := newStore(t, f).Apply(context.Background(), model.Plan{Changes: ch, Refs: map[string]int{"device:R": 1}}, model.Apply)
	require.NoError(t, err)
	var names []any
	for _, r := range f.reqs {
		names = append(names, r.body["name"])
	}
	assert.Equal(t, []any{"bond1", "sfp1", "a-vlan10"}, names)
}

func TestFieldErrorsSoAsMensagens(t *testing.T) {
	assert.Equal(t, "custom_fields.serial: X; name: Nome repetido.; platform: Só ZTE. Outra.",
		fieldErrors([]byte(`{"platform": ["Só ZTE.", "Outra."], "name": "Nome repetido.", "custom_fields": {"serial": "X"}}`)))
	// Aninhados: lista de objetos (tags) e erro geral.
	assert.Equal(t, "__all__: Nome e site repetidos.; tags.1.name: Não existe.",
		fieldErrors([]byte(`{"tags": [{}, {"name": ["Não existe."]}], "__all__": ["Nome e site repetidos."]}`)))
	assert.Equal(t, "erro: Falhou.", fieldErrors([]byte(`["Falhou."]`)))
	assert.Contains(t, fieldErrors([]byte("<html>")), "não é JSON (6 bytes")
	assert.Equal(t, "resposta sem corpo", fieldErrors(nil))
	assert.Equal(t, "resposta sem mensagem de validação (2 bytes)", fieldErrors([]byte("{}")))
	assert.True(t, strings.HasPrefix(errRef{"device", "SW-1"}.Error(), RefErrorPrefix))
}

func TestApplyTipoLAGAntesDasMembros(t *testing.T) {
	f := &writeNetBox{t: t}
	var ch []model.Change
	ch = append(ch, cs(model.KindInterface, model.OpCreate, "R|ether5", 0, "device", "R", "name", "ether5", "type", "1000base-t", "lag", "R|uplink-bond")...)
	ch = append(ch, cs(model.KindInterface, model.OpUpdate, "R|ether1", 31, "lag", "R|uplink-bond")...)
	ch = append(ch, cs(model.KindInterface, model.OpUpdate, "R|uplink-bond", 30, "type", "lag")...)
	refs := map[string]int{"device:R": 1, "interface:R|uplink-bond": 30, "interface:R|ether1": 31}
	_, err := newStore(t, f).Apply(context.Background(), model.Plan{Changes: ch, Refs: refs}, model.Apply)
	require.NoError(t, err)
	var order []string
	for _, r := range f.reqs {
		order = append(order, r.method+" "+r.path)
	}
	assert.Equal(t, []string{"PATCH /api/dcim/interfaces/30/", "POST /api/dcim/interfaces/", "PATCH /api/dcim/interfaces/31/"}, order)
}

func TestDryRunContaRepetidaUmaVez(t *testing.T) {
	c := cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A")
	res, err := newStore(t, &writeNetBox{t: t}).Apply(context.Background(), model.Plan{Changes: append(c, c...)}, model.DryRun)
	require.NoError(t, err)
	assert.Len(t, res.Planned, 1)
}

func TestApplyTipoLAGNumPatchProprio(t *testing.T) {
	f := &writeNetBox{t: t, fail: "/api/dcim/interfaces/30/"}
	ch := cs(model.KindInterface, model.OpUpdate, "R|bond1", 30, "type", "lag", "description", "x")
	res, err := newStore(t, f).Apply(context.Background(), model.Plan{Changes: ch}, model.Apply)
	require.Error(t, err)
	assert.Len(t, res.Failed, 2)
	require.Len(t, f.reqs, 2, "tipo e descrição em PATCHes separados")
	assert.Equal(t, map[string]any{"type": "lag"}, f.reqs[0].body)
}

func TestApplyCanceladoNaoTentaOResto(t *testing.T) {
	f := &writeNetBox{t: t}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := newStore(t, f).Apply(ctx, importPlan(), model.Apply)
	require.Error(t, err)
	assert.Empty(t, f.reqs, "nada é tentado depois do cancelamento")
	assert.Len(t, res.Failed, len(importPlan().Changes))
	assert.Contains(t, res.Failed[0].Error, "não tentada")
}

func TestVLANScopedPeloGrupo(t *testing.T) {
	groups := map[int64]bool{1: false, 2: true}
	assert.False(t, vlanScoped(nbapi.VLAN{}, groups), "global")
	assert.False(t, vlanScoped(nbapi.VLAN{Group: &nbapi.BriefVLANGroup{Id: new(int64(1))}}, groups), "grupo sem escopo")
	assert.True(t, vlanScoped(nbapi.VLAN{Group: &nbapi.BriefVLANGroup{Id: new(int64(2))}}, groups), "grupo restrito a site")
	assert.True(t, vlanScoped(nbapi.VLAN{Site: &nbapi.BriefSite{}}, groups))
}

func TestApplyRecusaAtualizacaoSemRotaAntesDeGravar(t *testing.T) {
	f := &writeNetBox{t: t}
	ch := append(cs(model.KindDevice, model.OpUpdate, "SW", 7, "serial", "A"), cs(model.KindVLAN, model.OpUpdate, "100", 5, "name", "x")...)
	_, err := newStore(t, f).Apply(context.Background(), model.Plan{Changes: ch}, model.Apply)
	require.ErrorIs(t, err, ErrInvalidChange)
	assert.Empty(t, f.reqs, "nada gravado")
}

func TestR5_PortaInativaReleTagsAntesDeGravar(t *testing.T) {
	// Alguém pôs a tag "manutencao" depois do snapshot: ela fica.
	f := &writeNetBox{t: t, tags: map[string][]string{"/api/dcim/interfaces/70/": {"uplink-critico", "manutencao"}}}
	plan := model.Plan{
		Changes: cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "porta_inativa", "true"),
		Refs:    map[string]int{"tag:uplink-critico": 6, "tag:manutencao": 7, "tag:" + model.TagInactivePort: 5},
		IfTags:  map[string][]string{"SW|xe1": {"uplink-critico"}},
	}
	_, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, 1, f.gets)
	assert.Equal(t, map[string]any{"tags": []any{float64(5), float64(6), float64(7)}}, f.reqs[0].body)
}

func TestApplyPortaInativaSemIfTagsNoPlano(t *testing.T) {
	f := &writeNetBox{t: t, tags: map[string][]string{"/api/dcim/interfaces/70/": {"monitorar"}}}
	plan := model.Plan{Changes: cs(model.KindInterface, model.OpUpdate, "SW|xe1", 70, "porta_inativa", "true"),
		Refs: map[string]int{"tag:monitorar": 3, "tag:" + model.TagInactivePort: 5}}
	_, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"tags": []any{float64(3), float64(5)}}, f.reqs[0].body)
}

// conexoesPlan: bundle novo com um cabo existente e um novo, wireless link
// novo, retirada e devolução de conexões (M4.7).
func conexoesPlan() model.Plan {
	var ch []model.Change
	add := func(c []model.Change) { ch = append(ch, c...) }
	add(cs(model.KindCable, model.OpCreate, "A|e2~B|e2", 0, "a", "A|e2", "b", "B|e2", "bundle", "A ↔ B", "tags", model.TagImported))
	add(cs(model.KindCable, model.OpUpdate, "A|e1~B|e1", 10, "bundle", "A ↔ B"))
	add(cs(model.KindCableBundle, model.OpCreate, "A ↔ B", 0, "name", "A ↔ B"))
	add(cs(model.KindWirelessLink, model.OpCreate, "A|wlan1~C|wlan1", 0, "a", "A|wlan1", "b", "C|wlan1", "tags", model.TagImported))
	add(cs(model.KindCable, model.OpUpdate, "B|e4~C|e4", 13, "status", model.LinkDecommissioning))
	add(cs(model.KindWirelessLink, model.OpUpdate, "A|wlan2~C|wlan2", 7, "status", model.LinkConnected))
	return model.Plan{Changes: ch, Refs: map[string]int{
		"interface:A|e2": 21, "interface:B|e2": 22, "interface:A|wlan1": 31, "interface:C|wlan1": 32, "tag:" + model.TagImported: 4,
	}}
}

func TestApplyConexoes(t *testing.T) {
	f := &writeNetBox{t: t}
	res, err := newStore(t, f).Apply(context.Background(), conexoesPlan(), model.Apply)
	require.NoError(t, err)
	assert.Len(t, res.Applied, len(conexoesPlan().Changes))

	bundle := f.find(http.MethodPost, "/api/dcim/cable-bundles/")
	require.Len(t, bundle, 1)
	assert.Equal(t, "A ↔ B", bundle[0].body["name"])
	bundleID := float64(res.Created[model.RefKey(model.KindCableBundle, "A ↔ B")])
	require.NotZero(t, bundleID)

	cable := f.find(http.MethodPost, "/api/dcim/cables/")
	require.Len(t, cable, 1)
	assert.Equal(t, bundleID, cable[0].body["bundle"], "o cabo novo já entra no bundle criado antes")
	assert.Equal(t, model.LinkConnected, cable[0].body["status"])
	assert.Equal(t, map[string]any{"bundle": bundleID}, f.find(http.MethodPatch, "/api/dcim/cables/10/")[0].body)
	assert.Equal(t, map[string]any{"status": model.LinkDecommissioning}, f.find(http.MethodPatch, "/api/dcim/cables/13/")[0].body)

	wl := f.find(http.MethodPost, "/api/wireless/wireless-links/")
	require.Len(t, wl, 1)
	assert.Equal(t, float64(31), wl[0].body["interface_a"])
	assert.Equal(t, float64(32), wl[0].body["interface_b"])
	assert.Equal(t, model.LinkConnected, wl[0].body["status"])
	assert.Equal(t, []any{float64(4)}, wl[0].body["tags"])
	assert.Equal(t, map[string]any{"status": model.LinkConnected}, f.find(http.MethodPatch, "/api/wireless/wireless-links/7/")[0].body)

	// Ordem: o bundle antes dos cabos que apontam para ele.
	idx := func(method, path string) int {
		return slices.IndexFunc(f.reqs, func(r request) bool { return r.method == method && r.path == path })
	}
	assert.Less(t, idx(http.MethodPost, "/api/dcim/cable-bundles/"), idx(http.MethodPost, "/api/dcim/cables/"))
	assert.Less(t, idx(http.MethodPost, "/api/dcim/cable-bundles/"), idx(http.MethodPatch, "/api/dcim/cables/10/"))
}

func TestR2_ConexoesEmDryRunNaoChamamAPI(t *testing.T) {
	f := &writeNetBox{t: t}
	res, err := newStore(t, f).Apply(context.Background(), conexoesPlan(), model.DryRun)
	require.NoError(t, err)
	assert.Len(t, res.Planned, len(conexoesPlan().Changes))
	assert.Empty(t, f.reqs)
}

func TestApplyStatusDeConexaoInvalido(t *testing.T) {
	f := &writeNetBox{t: t}
	_, err := newStore(t, f).Apply(context.Background(), model.Plan{Changes: cs(model.KindCable, model.OpUpdate, "A|e1~B|e1", 10, "status", "apagado")}, model.Apply)
	require.ErrorIs(t, err, ErrInvalidChange)
	assert.Empty(t, f.reqs)
}

func TestApplyGravaPerfilDeCredencialNoCustomField(t *testing.T) {
	f := &writeNetBox{t: t}
	plan := model.Plan{Changes: cs(model.KindDevice, model.OpUpdate, "SW", 7, model.FieldCredentialProfile, " padrao-huawei ", model.FieldDescription, "galpão")}
	_, err := newStore(t, f).Apply(context.Background(), plan, model.Apply)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"description": "galpão", "custom_fields": map[string]any{"credential_profile": "padrao-huawei"}},
		f.find(http.MethodPatch, "/api/dcim/devices/7/")[0].body)
}
