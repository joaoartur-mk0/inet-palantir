package netdisco

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
)

// Observer lê do Netdisco devices, portas, vizinhos, VLANs e IPs.
type Observer struct {
	client    *Client
	workers   int           // devices lidos ao mesmo tempo (R12)
	perDevice time.Duration // prazo para todas as leituras de um device (R12)
	log       *slog.Logger
	now       func() time.Time
}

// NewObserver cria o observador. workers e perDevice vêm da configuração
// (netdisco.concurrency e concurrency.per_device_timeout).
func NewObserver(c *Client, workers int, perDevice time.Duration, log *slog.Logger) *Observer {
	return &Observer{client: c, workers: max(workers, 1), perDevice: perDevice, log: log, now: time.Now}
}

var _ sources.Observer = (*Observer)(nil)

// Name implementa sources.Observer.
func (o *Observer) Name() string { return string(model.OriginNetdisco) }

// deviceData é tudo o que foi lido de um device.
type deviceData struct {
	ip        string
	dev       *Device
	ports     []Port
	portVLANs []PortVLAN
	vlans     []VLAN
	ips       []DeviceIP
	modules   []Module
}

// Observe implementa sources.Observer. Falha ao listar devices é erro da
// fonte inteira; falha num device vira Failure e o ciclo continua (R11).
func (o *Observer) Observe(ctx context.Context, scope sources.Scope) (*model.Observation, error) {
	obs := &model.Observation{Source: model.OriginNetdisco, At: o.now().UTC()}
	list, err := o.client.Devices(ctx)
	if err != nil {
		return nil, fmt.Errorf("listar devices do netdisco: %w", err)
	}

	// Nome de cada IP, para dar nome aos vizinhos descobertos pelo Netdisco.
	names := map[string]string{}
	var todo []DeviceSummary
	for _, d := range list {
		ip := string(d.IP)
		if ip == "" {
			continue
		}
		name := cmp.Or(string(d.Name), string(d.DNS))
		if name != "" {
			names[ip] = name
		}
		addr, _ := netip.ParseAddr(ip)
		// Sem nome na lista, só o detalhe decide se entra no escopo.
		if scope.Match(name, addr) || (name == "" && !scope.All()) {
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
				failures[i] = &model.Failure{Device: deviceLabel(d), Error: ctx.Err().Error()}
				return
			}
			data, err := o.readDevice(ctx, string(d.IP))
			if err != nil {
				o.log.WarnContext(ctx, "falha ao ler device do netdisco", "device", deviceLabel(d), "erro", err)
				failures[i] = &model.Failure{Device: deviceLabel(d), Error: err.Error()}
				return
			}
			results[i] = data
		})
	}
	wg.Wait()

	var read []*deviceData
	for i, r := range results {
		if f := failures[i]; f != nil {
			obs.Failures = append(obs.Failures, *f)
			continue
		}
		name := deviceName(r)
		addr, _ := netip.ParseAddr(r.ip)
		if !scope.Match(name, addr) {
			continue
		}
		names[r.ip] = name
		read = append(read, r)
	}
	for _, r := range read {
		o.convert(obs, r, names)
	}
	sortObservation(obs)
	return obs, nil
}

func deviceLabel(d DeviceSummary) string {
	return cmp.Or(string(d.Name), string(d.DNS), string(d.IP))
}

func deviceName(r *deviceData) string {
	return cmp.Or(string(r.dev.Name), string(r.dev.DNS), r.ip)
}

func (o *Observer) readDevice(ctx context.Context, ip string) (*deviceData, error) {
	ctx, cancel := context.WithTimeout(ctx, o.perDevice)
	defer cancel()
	r := &deviceData{ip: ip}
	var err error
	if r.dev, err = o.client.Device(ctx, ip); err != nil {
		return nil, err
	}
	if r.ports, err = o.client.Ports(ctx, ip); err != nil {
		return nil, err
	}
	if r.portVLANs, err = o.client.PortVLANs(ctx, ip); err != nil {
		return nil, err
	}
	if r.vlans, err = o.client.VLANs(ctx, ip); err != nil {
		return nil, err
	}
	if r.ips, err = o.client.DeviceIPs(ctx, ip); err != nil {
		return nil, err
	}
	if r.modules, err = o.client.Modules(ctx, ip); err != nil {
		return nil, err
	}
	return r, nil
}

func (o *Observer) convert(obs *model.Observation, r *deviceData, names map[string]string) {
	name := deviceName(r)
	d := r.dev
	dev := model.Device{
		Name:    name,
		Serial:  string(d.Serial),
		Version: string(d.OSVer),
		Model:   string(d.Model),
		Vendor:  string(d.Vendor),
		Origin:  model.OriginNetdisco,
		Platform: normalize.Platform(normalize.PlatformHint{
			OS: string(d.OS), Version: string(d.OSVer), Vendor: string(d.Vendor),
			Hardware: string(d.Model), Description: string(d.Description),
		}),
	}
	if ip, err := netip.ParseAddr(r.ip); err == nil {
		dev.MgmtIP = ip
		dev.IDs.NetdiscoIP = ip
	}
	if dev.Serial == "" {
		for _, m := range r.modules {
			if strings.EqualFold(string(m.Class), "chassis") && m.Serial != "" {
				dev.Serial = string(m.Serial)
				break
			}
		}
	}
	obs.Devices = append(obs.Devices, dev)

	native := map[string]uint16{}
	tagged := map[string][]uint16{}
	for _, pv := range r.portVLANs {
		vid, ok := vlanID(int64(pv.VLAN))
		if !ok {
			continue
		}
		port := string(pv.Port)
		if pv.Native {
			native[port] = vid
		} else {
			tagged[port] = append(tagged[port], vid)
		}
	}

	for _, p := range r.ports {
		port := string(p.Port)
		if port == "" {
			continue
		}
		it := model.Interface{
			Device:      name,
			Name:        port,
			IfIndex:     int(p.IfIndex),
			Type:        string(p.Type),
			Description: string(p.Name),
			AdminUp:     upDown(string(p.UpAdmin)),
			OperUp:      upDown(string(p.Up)),
			SpeedMbps:   speedMbps(string(p.Speed)),
			MTU:         int(p.MTU),
			MAC:         string(p.MAC),
			Parent:      string(p.SlaveOf),
			Origin:      model.OriginNetdisco,
		}
		if v, ok := native[port]; ok {
			it.NativeVLAN = &v
		}
		if t := tagged[port]; len(t) > 0 {
			slices.Sort(t)
			it.TaggedVLANs = slices.Compact(t)
			it.Mode = model.ModeTagged
		} else if it.NativeVLAN != nil {
			it.Mode = model.ModeAccess
		}
		obs.Interfaces = append(obs.Interfaces, it)

		if l, ok := neighbor(name, p, names); ok {
			obs.Links = append(obs.Links, l)
		}
	}

	for _, v := range r.vlans {
		if vid, ok := vlanID(int64(v.VLAN)); ok {
			obs.VLANs = append(obs.VLANs, model.VLAN{Device: name, ID: vid, Name: string(v.Description), Origin: model.OriginNetdisco})
		}
	}
	for _, ip := range r.ips {
		if p, ok := prefix(string(ip.Alias), string(ip.Subnet)); ok {
			obs.IPs = append(obs.IPs, model.IPAddr{Device: name, Interface: string(ip.Port), Address: p, Origin: model.OriginNetdisco})
		}
	}
}

// neighbor monta o enlace a partir dos campos remote_* da porta. O vizinho
// recebe o nome que o Netdisco conhece para o IP; senão o identificador
// LLDP (se não for um MAC) ou o IP. O Netdisco não informa o protocolo, então
// Source fica vazio.
func neighbor(local string, p Port, names map[string]string) (model.Link, bool) {
	rip, rport := string(p.RemoteIP), string(p.RemotePort)
	if rip == "" && rport == "" {
		return model.Link{}, false
	}
	remote := names[rip]
	if remote == "" {
		if id := string(p.RemoteID); id != "" && !isMAC(id) {
			remote = id
		}
	}
	remote = cmp.Or(remote, string(p.RemoteDNS), rip)
	if remote == "" {
		return model.Link{}, false
	}
	return model.Link{
		A:       model.IfRef{Device: local, Interface: string(p.Port)},
		B:       model.IfRef{Device: remote, Interface: rport},
		Origins: []model.Origin{model.OriginNetdisco},
	}, true
}

func isMAC(s string) bool {
	_, err := net.ParseMAC(s)
	return err == nil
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

var speedText = regexp.MustCompile(`^(?i)([\d.]+)\s*([kmgt]?)bps$`)

// speedMbps converte o texto de velocidade do Netdisco ("100 Gbps") em Mbps.
func speedMbps(s string) int64 {
	m := speedText.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(m[2]) {
	case "":
		v /= 1e6
	case "k":
		v /= 1e3
	case "g":
		v *= 1e3
	case "t":
		v *= 1e6
	}
	return int64(v)
}

func vlanID(v int64) (uint16, bool) {
	if v < 1 || v > 4094 {
		return 0, false
	}
	return uint16(v), true
}

// prefix junta o endereço e o tamanho da sub-rede; loopback fica de fora.
func prefix(addr, subnet string) (netip.Prefix, bool) {
	a, err := netip.ParseAddr(addr)
	if err != nil || a.IsLoopback() {
		return netip.Prefix{}, false
	}
	bits := a.BitLen()
	if s, err := netip.ParsePrefix(subnet); err == nil {
		bits = s.Bits()
	}
	return netip.PrefixFrom(a, bits), true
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
