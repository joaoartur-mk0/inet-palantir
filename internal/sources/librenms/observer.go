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
	"sync"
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

// NewObserver cria o observador. workers e perDevice vêm da configuração
// (librenms.concurrency e concurrency.per_device_timeout).
func NewObserver(c *Client, workers int, perDevice time.Duration, log *slog.Logger) *Observer {
	return &Observer{client: c, workers: max(workers, 1), perDevice: perDevice, log: log, now: time.Now}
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

	// Nome de cada device_id, para dar nome aos vizinhos.
	names := map[int64]string{}
	var todo []Device
	for _, d := range list {
		names[int64(d.ID)] = deviceName(d)
		if scope.Match(deviceName(d), mgmtIP(d)) {
			todo = append(todo, d)
		}
	}

	results := make([]*deviceData, len(todo))
	failures := make([]*model.Failure, len(todo))
	sem := make(chan struct{}, o.workers)
	var wg sync.WaitGroup
	for i, d := range todo {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				failures[i] = &model.Failure{Device: deviceName(d), Error: ctx.Err().Error()}
				return
			}
			data, err := o.readDevice(ctx, d)
			if err != nil {
				o.log.WarnContext(ctx, "falha ao ler device do librenms", "device", deviceName(d), "erro", err)
				failures[i] = &model.Failure{Device: deviceName(d), Error: err.Error()}
				return
			}
			results[i] = data
		})
	}
	wg.Wait()

	for i, r := range results {
		if f := failures[i]; f != nil {
			obs.Failures = append(obs.Failures, *f)
			continue
		}
		convert(obs, r, names)
	}
	sortObservation(obs)
	return obs, nil
}

// deviceName: sysName, ou o hostname cadastrado (que pode ser um IP).
func deviceName(d Device) string {
	return cmp.Or(strings.TrimSpace(string(d.SysName)), strings.TrimSpace(string(d.Hostname)), strconv.FormatInt(int64(d.ID), 10))
}

func mgmtIP(d Device) netip.Addr {
	for _, s := range []string{string(d.IP), string(d.Hostname)} {
		if a, err := netip.ParseAddr(s); err == nil {
			return a
		}
	}
	return netip.Addr{}
}

func (o *Observer) readDevice(ctx context.Context, d Device) (*deviceData, error) {
	ctx, cancel := context.WithTimeout(ctx, o.perDevice)
	defer cancel()
	id := int64(d.ID)
	r := &deviceData{dev: d}
	var err error
	if r.ports, err = o.client.Ports(ctx, id); err != nil {
		return nil, err
	}
	if r.vlans, err = o.client.VLANs(ctx, id); err != nil {
		return nil, err
	}
	if r.links, err = o.client.Links(ctx, id); err != nil {
		return nil, err
	}
	if r.addresses, err = o.client.Addresses(ctx, id); err != nil {
		return nil, err
	}
	if r.stack, err = o.client.PortStack(ctx, id); err != nil {
		return nil, err
	}
	if r.inventory, err = o.client.Inventory(ctx, id); err != nil {
		return nil, err
	}
	return r, nil
}

func convert(obs *model.Observation, r *deviceData, names map[int64]string) {
	d := r.dev
	name := deviceName(d)
	dev := model.Device{
		Name:    name,
		MgmtIP:  mgmtIP(d),
		Serial:  string(d.Serial),
		Version: string(d.Version),
		Model:   string(d.Hardware),
		Origin:  model.OriginLibreNMS,
		IDs:     model.ExternalIDs{LibreNMS: int(d.ID)},
		Platform: normalize.Platform(normalize.PlatformHint{
			OS: string(d.OS), Version: string(d.Version), Hardware: string(d.Hardware), Description: string(d.SysDescr),
		}),
	}
	if dev.Serial == "" {
		dev.Serial = chassisSerial(r.inventory)
	}
	obs.Devices = append(obs.Devices, dev)

	portName := map[int64]string{}
	for _, p := range r.ports {
		portName[int64(p.ID)] = cmp.Or(string(p.IfName), string(p.IfDescr))
	}
	parent := map[int64]string{}
	for _, m := range r.stack {
		hi, lo := int64(m.HighPortID), int64(m.LowPortID)
		if hi > 0 && lo > 0 && portName[hi] != "" {
			parent[lo] = portName[hi]
		}
	}

	for _, p := range r.ports {
		pname := portName[int64(p.ID)]
		if bool(p.Deleted) || pname == "" {
			continue
		}
		it := model.Interface{
			Device:      name,
			Name:        pname,
			IfIndex:     int(p.IfIndex),
			Type:        string(p.IfType),
			Description: description(p),
			AdminUp:     upDown(string(p.AdminStatus)),
			OperUp:      upDown(string(p.OperStatus)),
			SpeedMbps:   int64(p.Speed) / 1_000_000,
			MTU:         int(p.MTU),
			MAC:         formatMAC(string(p.PhysAddress)),
			Parent:      parent[int64(p.ID)],
			Origin:      model.OriginLibreNMS,
		}
		var tagged, untagged []uint16
		for _, v := range p.VLANs {
			vid, ok := vlanID(int64(v.VLAN))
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
		if len(p.VLANs) == 0 {
			if vid, ok := vlanID(int64(p.IfVlan)); ok {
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
		if !bool(l.Active) || local == "" || remote == "" {
			continue
		}
		obs.Links = append(obs.Links, model.Link{
			A:       model.IfRef{Device: name, Interface: local},
			B:       model.IfRef{Device: remote, Interface: string(l.RemotePort)},
			Source:  linkSource(string(l.Protocol)),
			Origins: []model.Origin{model.OriginLibreNMS},
		})
	}

	for _, v := range r.vlans {
		if vid, ok := vlanID(int64(v.VLAN)); ok {
			obs.VLANs = append(obs.VLANs, model.VLAN{Device: name, ID: vid, Name: string(v.Name), Origin: model.OriginLibreNMS})
		}
	}
	for _, a := range r.addresses {
		if p, ok := address(a); ok {
			obs.IPs = append(obs.IPs, model.IPAddr{Device: name, Interface: portName[int64(a.PortID)], Address: p, Origin: model.OriginLibreNMS})
		}
	}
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

func upDown(s string) *bool {
	switch strings.ToLower(s) {
	case "up":
		return new(true)
	case "down", "lowerlayerdown", "notpresent":
		return new(false)
	}
	return nil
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

func vlanID(v int64) (uint16, bool) {
	if v < 1 || v > 4094 {
		return 0, false
	}
	return uint16(v), true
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

func sortObservation(o *model.Observation) {
	slices.SortFunc(o.Devices, func(a, b model.Device) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(o.Interfaces, func(a, b model.Interface) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Name, b.Name))
	})
	slices.SortFunc(o.Links, func(a, b model.Link) int {
		return cmp.Or(cmp.Compare(a.A.Device, b.A.Device), cmp.Compare(a.A.Interface, b.A.Interface),
			cmp.Compare(a.B.Device, b.B.Device), cmp.Compare(a.B.Interface, b.B.Interface))
	})
	slices.SortFunc(o.VLANs, func(a, b model.VLAN) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(o.IPs, func(a, b model.IPAddr) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Address.String(), b.Address.String()))
	})
	slices.SortFunc(o.Failures, func(a, b model.Failure) int { return cmp.Compare(a.Device, b.Device) })
}
