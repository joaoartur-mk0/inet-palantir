package librenms

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
)

// Observer lê do LibreNMS devices, portas e estado, VLANs, enlaces, IPs e
// inventário. É o especialista em estado (R9).
type Observer struct {
	client    *Client
	workers   int           // devices lidos ao mesmo tempo (R12)
	perDevice time.Duration // prazo para todas as leituras de um device (R12)
	log       *slog.Logger
	now       func() time.Time
}

// NewObserver cria o observador. concurrency (librenms.concurrency) define
// quantos devices são lidos ao mesmo tempo (sources.DeviceWorkers);
// perDevice vem de concurrency.per_device_timeout.
func NewObserver(c *Client, concurrency int, perDevice time.Duration, log *slog.Logger) *Observer {
	return &Observer{client: c, workers: sources.DeviceWorkers(concurrency), perDevice: perDevice, log: log, now: time.Now}
}

var _ sources.Observer = (*Observer)(nil)

// Name implementa sources.Observer.
func (o *Observer) Name() string { return string(model.OriginLibreNMS) }

type deviceData struct {
	dev       Device
	ports     []Port
	vlans     []VLAN
	links     []Link
	addresses []Address
	stack     []StackMapping
	inventory []Inventory
}

// Observe implementa sources.Observer. Falha ao listar devices é erro da
// fonte inteira; falha num device vira Failure e o ciclo continua (R11).
func (o *Observer) Observe(ctx context.Context, scope sources.Scope) (*model.Observation, error) {
	obs := &model.Observation{Source: model.OriginLibreNMS, At: o.now().UTC()}
	list, err := o.client.Devices(ctx)
	if err != nil {
		return nil, fmt.Errorf("listar devices do librenms: %w", err)
	}

	// Nome de cada device_id, para dar nome aos vizinhos. Devices desativados
	// no LibreNMS não são consultados: o estado deles está parado e não
	// pode vencer como especialista (R9).
	names := map[int64]string{}
	ips := map[int64]string{}
	platforms := map[int64]string{} // para o nome canônico da porta do vizinho
	order := make([]int64, 0, len(list))
	for _, d := range list {
		order = append(order, int64(d.ID))
		names[int64(d.ID)] = deviceName(d)
		if a := mgmtIP(d); a.IsValid() {
			ips[int64(d.ID)] = a.String()
		}
		platforms[int64(d.ID)] = platformOf(d)
	}
	sources.UniqueNames(names, order, func(id int64) string { return ips[id] })
	var todo []Device
	for _, d := range list {
		obs.Listed = append(obs.Listed, model.Listed{IP: mgmtIP(d), LibreNMS: int(d.ID)})
		in := sources.InScope(scope, deviceName(d), names[int64(d.ID)], mgmtIP(d))
		if bool(d.Disabled) {
			// Pedido pelo nome (--device), o device desativado vira aviso, para
			// não parecer que ele não existe.
			if !scope.All() && in {
				obs.Failures = append(obs.Failures, model.Failure{Device: names[int64(d.ID)], Error: "desativado no LibreNMS (não é consultado)"})
			}
			continue
		}
		if in {
			todo = append(todo, d)
		}
	}

	label := func(d Device) string { return names[int64(d.ID)] } // o mesmo nome da observação
	results, failures := sources.ReadDevices(ctx, todo, o.workers, label, o.readDevice, func(d Device, err error) {
		o.log.WarnContext(ctx, "falha ao ler device do librenms", "device", label(d), "erro", err)
	})
	obs.Failures = append(obs.Failures, failures...)
	for _, r := range results {
		if r != nil {
			convert(obs, *r, names, platforms)
		}
	}
	sources.SortObservation(obs)
	return obs, nil
}

// deviceName: sysName, ou o hostname cadastrado (que pode ser um IP).
func deviceName(d Device) string {
	return cmp.Or(strings.TrimSpace(string(d.SysName)), strings.TrimSpace(string(d.Hostname)), strconv.FormatInt(int64(d.ID), 10))
}

func platformOf(d Device) string {
	return normalize.Platform(normalize.PlatformHint{
		OS: string(d.OS), Version: string(d.Version), Hardware: string(d.Hardware), Description: string(d.SysDescr),
	})
}

func mgmtIP(d Device) netip.Addr {
	for _, s := range []string{string(d.IP), string(d.Hostname)} {
		if a, err := netip.ParseAddr(s); err == nil {
			return a
		}
	}
	return netip.Addr{}
}

func (o *Observer) readDevice(ctx context.Context, d Device) (deviceData, error) {
	ctx, cancel := context.WithTimeout(ctx, o.perDevice)
	defer cancel()
	id := int64(d.ID)
	r := deviceData{dev: d}
	// Leituras independentes ao mesmo tempo, dentro do prazo do device.
	err := sources.Concurrent(ctx,
		func(ctx context.Context) (err error) { r.ports, err = o.client.Ports(ctx, id); return },
		func(ctx context.Context) (err error) { r.vlans, err = o.client.VLANs(ctx, id); return },
		func(ctx context.Context) (err error) { r.links, err = o.client.Links(ctx, id); return },
		func(ctx context.Context) (err error) { r.addresses, err = o.client.Addresses(ctx, id); return },
		func(ctx context.Context) (err error) { r.stack, err = o.client.PortStack(ctx, id); return },
		func(ctx context.Context) (err error) { r.inventory, err = o.client.Inventory(ctx, id); return },
	)
	return r, err
}

func convert(obs *model.Observation, r deviceData, names map[int64]string, platforms map[int64]string) {
	d := r.dev
	name := names[int64(d.ID)]
	dev := model.Device{
		Name:     name,
		MgmtIP:   mgmtIP(d),
		Serial:   string(d.Serial),
		Version:  string(d.Version),
		Model:    string(d.Hardware),
		Origin:   model.OriginLibreNMS,
		IDs:      model.ExternalIDs{LibreNMS: int(d.ID)},
		Platform: platformOf(d),
	}
	if dev.Serial == "" {
		dev.Serial = chassisSerial(r.inventory)
	}
	obs.Devices = append(obs.Devices, dev)

	// Nomes já canônicos na fonte (normalize.CanonicalIfName).
	portName := map[int64]string{}
	for _, p := range r.ports {
		if bool(p.Deleted) || bool(p.Disabled) {
			// Removida, ou com a coleta desligada (estado parado não vence
			// como especialista, R9): nem interface, nem ponta de enlace, nem pai.
			continue
		}
		if n := cmp.Or(string(p.IfName), string(p.IfDescr)); n != "" {
			portName[int64(p.ID)] = normalize.CanonicalIfName(dev.Platform, n)
		}
	}
	parent := stackParents(r.stack, portName)
	aggregate := map[string]bool{} // porta com membros: agregação, camada 2
	for _, par := range parent {
		aggregate[par] = true
	}

	for _, p := range r.ports {
		pname := portName[int64(p.ID)]
		if bool(p.Deleted) || bool(p.Disabled) || pname == "" {
			continue
		}
		it := model.Interface{
			Device:      name,
			Name:        pname,
			IfIndex:     int(p.IfIndex),
			Type:        string(p.IfType),
			Description: description(p),
			AdminUp:     sources.UpDown(string(p.AdminStatus)),
			OperUp:      sources.UpDown(string(p.OperStatus)),
			SpeedMbps:   int64(p.Speed) / 1_000_000,
			MTU:         int(p.MTU),
			MAC:         formatMAC(string(p.PhysAddress)),
			Parent:      parent[int64(p.ID)],
			Origin:      model.OriginLibreNMS,
		}
		var tagged, untagged []uint16
		for _, v := range p.VLANs {
			vid, ok := sources.VLANID(int64(v.VLAN))
			if !ok {
				continue
			}
			if v.Untagged {
				untagged = append(untagged, vid)
			} else {
				tagged = append(tagged, vid)
			}
		}
		if vid, ok := nativeVLAN(untagged, int64(p.IfVlan)); ok {
			it.NativeVLAN = &vid
		}
		// Sem a lista de VLANs, o ifVlan (PVID) só vale para portas de
		// camada 2; loopback, NULL0, console e portas roteadas não têm VLAN.
		if len(p.VLANs) == 0 && (sources.L2PortType(string(p.IfType)) || aggregate[pname]) {
			if vid, ok := sources.VLANID(int64(p.IfVlan)); ok {
				it.NativeVLAN = &vid
			}
		}
		if len(tagged) > 0 {
			slices.Sort(tagged)
			it.TaggedVLANs = slices.Compact(tagged)
			it.Mode = model.ModeTagged
		} else if len(p.VLANs) > 0 && it.NativeVLAN != nil {
			it.Mode = model.ModeAccess
		}
		obs.Interfaces = append(obs.Interfaces, it)
	}

	for _, l := range r.links {
		local := portName[int64(l.LocalPortID)]
		remote := names[int64(l.RemoteDeviceID)]
		if remote == "" {
			remote = strings.TrimSpace(string(l.RemoteHostname))
		}
		inactive := l.Active != nil && !bool(*l.Active) // ausente não é inativo
		if inactive || local == "" || remote == "" {
			continue
		}
		obs.Links = append(obs.Links, model.Link{
			A:       model.IfRef{Device: name, Interface: local},
			B:       model.IfRef{Device: remote, Interface: normalize.CanonicalIfName(platforms[int64(l.RemoteDeviceID)], string(l.RemotePort))},
			Source:  linkSource(string(l.Protocol)),
			Origins: []model.Origin{model.OriginLibreNMS},
		})
	}

	for _, v := range r.vlans {
		if vid, ok := sources.VLANID(int64(v.VLAN)); ok {
			obs.VLANs = append(obs.VLANs, model.VLAN{Device: name, ID: vid, Name: string(v.Name), Origin: model.OriginLibreNMS})
		}
	}
	for _, a := range r.addresses {
		if p, ok := address(a); ok {
			obs.IPs = append(obs.IPs, model.IPAddr{Device: name, Interface: portName[int64(a.PortID)], Address: p, Origin: model.OriginLibreNMS})
		}
	}
}

// stackParents lê o port_stack (ifStackTable): high fica sobre low. Para
// agregação (Eth-Trunk, bond), low é o membro e o pai é high; para
// subinterface (GE0/0/1.100 sobre GE0/0/1), high é a subinterface e o pai
// é low.
func stackParents(stack []StackMapping, portName map[int64]string) map[int64]string {
	parent := map[int64]string{}
	for _, m := range stack {
		hi, lo := int64(m.HighPortID), int64(m.LowPortID)
		hn, ln := portName[hi], portName[lo]
		if hn == "" || ln == "" {
			continue
		}
		child, par := lo, hn
		if strings.HasPrefix(hn, ln+".") {
			child, par = hi, ln
		}
		if prev, ok := parent[child]; !ok || par < prev {
			parent[child] = par
		}
	}
	return parent
}

// description: ifAlias, a não ser que só repita o nome da interface.
func description(p Port) string {
	a := strings.TrimSpace(string(p.IfAlias))
	if a == string(p.IfName) || a == string(p.IfDescr) {
		return ""
	}
	return a
}

// chassisSerial: serial do item de classe chassis no topo do inventário.
func chassisSerial(inv []Inventory) string {
	for _, top := range []bool{true, false} {
		for _, i := range inv {
			if strings.EqualFold(string(i.Class), "chassis") && i.Serial != "" && (!top || i.ContainedIn == 0) {
				return strings.TrimSpace(string(i.Serial))
			}
		}
	}
	return ""
}

// formatMAC: o LibreNMS guarda o MAC sem separadores (aabbccddeeff).
func formatMAC(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 12 {
		s = strings.Join([]string{s[0:2], s[2:4], s[4:6], s[6:8], s[8:10], s[10:12]}, ":")
	}
	if m, err := net.ParseMAC(s); err == nil {
		return m.String()
	}
	return ""
}

// nativeVLAN escolhe a VLAN nativa entre as entradas sem tag: a que bate
// com o PVID (ifVlan); senão a menor. Algumas portas Huawei trazem mais de
// uma entrada sem tag.
func nativeVLAN(untagged []uint16, pvid int64) (uint16, bool) {
	if len(untagged) == 0 {
		return 0, false
	}
	for _, v := range untagged {
		if int64(v) == pvid {
			return v, true
		}
	}
	return slices.Min(untagged), true
}

func linkSource(p string) model.LinkSource {
	switch strings.ToLower(p) {
	case "lldp":
		return model.LinkLLDP
	case "cdp":
		return model.LinkCDP
	case "mndp":
		return model.LinkMNDP
	}
	return ""
}

// address monta o endereço com o prefixo; loopback fica de fora (não é
// endereço de rede a reconciliar).
func address(a Address) (netip.Prefix, bool) {
	if ip, err := netip.ParseAddr(string(a.IPv4)); err == nil && a.IPv4Len > 0 && a.IPv4Len <= 32 && !ip.IsLoopback() {
		return netip.PrefixFrom(ip, int(a.IPv4Len)), true
	}
	for _, s := range []string{string(a.IPv6Comp), string(a.IPv6)} {
		if ip, err := netip.ParseAddr(s); err == nil && a.IPv6Len > 0 && a.IPv6Len <= 128 && !ip.IsLoopback() {
			return netip.PrefixFrom(ip, int(a.IPv6Len)), true
		}
	}
	return netip.Prefix{}, false
}
