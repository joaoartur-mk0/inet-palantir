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

// NewObserver cria o observador. concurrency (netdisco.concurrency) define
// quantos devices são lidos ao mesmo tempo (sources.DeviceWorkers);
// perDevice vem de concurrency.per_device_timeout.
func NewObserver(c *Client, concurrency int, perDevice time.Duration, log *slog.Logger) *Observer {
	return &Observer{client: c, workers: sources.DeviceWorkers(concurrency), perDevice: perDevice, log: log, now: time.Now}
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
	// A lista já traz name e dns (os mesmos campos do detalhe), então o
	// escopo é decidido aqui, sem ler devices fora dele.
	names := map[string]string{}
	original := map[string]string{}
	platforms := map[string]string{} // plataforma de cada IP, para o nome canônico da porta do vizinho
	var order []string
	for _, d := range list {
		ip := string(d.IP)
		if ip == "" {
			continue
		}
		order = append(order, ip)
		name := cmp.Or(string(d.Name), string(d.DNS), ip)
		names[ip], original[ip] = name, name
		platforms[ip] = normalize.Platform(normalize.PlatformHint{
			OS: string(d.OS), Version: string(d.OSVer), Vendor: string(d.Vendor), Hardware: string(d.Model),
		})
	}
	// Os nomes da lista são os mesmos do detalhe (name, dns): os nomes únicos
	// valem para o escopo, as falhas e a observação.
	sources.UniqueNames(names, order, func(ip string) string { return ip })
	var todo []DeviceSummary
	for _, d := range list {
		ip := string(d.IP)
		addr, _ := netip.ParseAddr(ip)
		if addr.IsValid() {
			obs.Listed = append(obs.Listed, model.Listed{IP: addr.Unmap()})
		}
		if ip != "" && sources.InScope(scope, original[ip], names[ip], addr) {
			todo = append(todo, d)
		}
	}

	label := func(d DeviceSummary) string { return names[string(d.IP)] }
	read := func(ctx context.Context, d DeviceSummary) (deviceData, error) { return o.readDevice(ctx, string(d.IP)) }
	results, failures := sources.ReadDevices(ctx, todo, o.workers, label, read, func(d DeviceSummary, err error) {
		o.log.WarnContext(ctx, "falha ao ler device do netdisco", "device", label(d), "erro", err)
	})
	obs.Failures = failures
	for _, r := range results {
		if r != nil {
			o.convert(obs, r, names, platforms)
		}
	}
	sources.SortObservation(obs)
	return obs, nil
}

func (o *Observer) readDevice(ctx context.Context, ip string) (deviceData, error) {
	ctx, cancel := context.WithTimeout(ctx, o.perDevice)
	defer cancel()
	r := deviceData{ip: ip}
	// Leituras independentes ao mesmo tempo, dentro do prazo do device.
	err := sources.Concurrent(ctx,
		func(ctx context.Context) (err error) { r.dev, err = o.client.Device(ctx, ip); return },
		func(ctx context.Context) (err error) { r.ports, err = o.client.Ports(ctx, ip); return },
		func(ctx context.Context) (err error) { r.portVLANs, err = o.client.PortVLANs(ctx, ip); return },
		func(ctx context.Context) (err error) { r.vlans, err = o.client.VLANs(ctx, ip); return },
		func(ctx context.Context) (err error) { r.ips, err = o.client.DeviceIPs(ctx, ip); return },
		func(ctx context.Context) (err error) { r.modules, err = o.client.Modules(ctx, ip); return },
	)
	return r, err
}

func (o *Observer) convert(obs *model.Observation, r *deviceData, names, platforms map[string]string) {
	name := names[r.ip]
	d := r.dev
	dev := model.Device{
		Name:    name,
		Serial:  string(d.Serial),
		Version: string(d.OSVer),
		Model:   string(d.Model),
		Vendor:  string(d.Vendor),
		MAC:     deviceMAC(string(d.MAC)),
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

	// Nomes já canônicos na fonte (normalize.CanonicalIfName).
	canon := func(n string) string { return normalize.CanonicalIfName(dev.Platform, n) }
	native := map[string]uint16{}
	tagged := map[string][]uint16{}
	for _, pv := range r.portVLANs {
		vid, ok := sources.VLANID(int64(pv.VLAN))
		if !ok {
			continue
		}
		port := canon(string(pv.Port))
		if pv.Native {
			native[port] = vid
		} else {
			tagged[port] = append(tagged[port], vid)
		}
	}

	// Porta com membros (pai de alguma) é agregação: camada 2, mesmo quando
	// o ifType é genérico (Eth-Trunk como propVirtual no Huawei).
	aggregate := map[string]bool{}
	for _, p := range r.ports {
		if m := string(p.SlaveOf); m != "" {
			aggregate[canon(m)] = true
		}
	}
	for _, p := range r.ports {
		if string(p.Port) == "" {
			continue
		}
		port := canon(string(p.Port))
		it := model.Interface{
			Device:      name,
			Name:        port,
			IfIndex:     int(p.IfIndex),
			Type:        string(p.Type),
			Description: description(p),
			AdminUp:     sources.UpDown(string(p.UpAdmin)),
			OperUp:      sources.UpDown(string(p.Up)),
			SpeedMbps:   speedMbps(string(p.Speed)),
			MTU:         int(p.MTU),
			MAC:         string(p.MAC),
			Parent:      canonOrEmpty(canon, string(p.SlaveOf)),
			Origin:      model.OriginNetdisco,
		}
		if v, ok := native[port]; ok {
			it.NativeVLAN = &v
		} else if v, ok := sources.VLANID(int64(p.PVID)); ok && (sources.L2PortType(string(p.Type)) || aggregate[port]) {
			// Sem linha nativa em port_vlans, o PVID é a VLAN nativa, também
			// em trunk (no Huawei, a PVID sai sem tag).
			it.NativeVLAN = &v
		}
		if t := tagged[port]; len(t) > 0 {
			slices.Sort(t)
			it.TaggedVLANs = slices.Compact(t)
			it.Mode = model.ModeTagged
		} else if _, fromPortVLANs := native[port]; fromPortVLANs {
			it.Mode = model.ModeAccess // só com a linha nativa de port_vlans; o PVID sozinho não diz o modo
		}
		obs.Interfaces = append(obs.Interfaces, it)

		if l, ok := neighbor(name, port, p, names, platforms); ok {
			obs.Links = append(obs.Links, l)
		}
	}

	for _, v := range r.vlans {
		if vid, ok := sources.VLANID(int64(v.VLAN)); ok {
			obs.VLANs = append(obs.VLANs, model.VLAN{Device: name, ID: vid, Name: string(v.Description), Origin: model.OriginNetdisco})
		}
	}
	for _, ip := range r.ips {
		if p, ok := prefix(string(ip.Alias), string(ip.Subnet)); ok {
			obs.IPs = append(obs.IPs, model.IPAddr{Device: name, Interface: canonOrEmpty(canon, string(ip.Port)), Address: p, Origin: model.OriginNetdisco})
		}
	}
}

// neighbor monta o enlace a partir dos campos remote_* da porta. O vizinho
// recebe o nome que o Netdisco conhece para o IP; senão o identificador
// LLDP (se não for um MAC) ou o IP. Fora do Netdisco, o IP, o MAC do chassi e
// o DNS anunciados vão em RemoteIDs, para a mescla achar o device. O
// Netdisco não informa o protocolo, então Source fica vazio.
func neighbor(local, localPort string, p Port, names, platforms map[string]string) (model.Link, bool) {
	rip, rport := string(p.RemoteIP), string(p.RemotePort)
	if rip == "" && rport == "" && deviceMAC(string(p.RemoteID)) == "" {
		return model.Link{}, false
	}
	remote := names[rip]
	if remote == "" {
		if id := string(p.RemoteID); id != "" && !isMAC(id) {
			remote = id
		}
	}
	// Sem nome, DNS nem IP, o MAC do chassi ainda identifica o vizinho (OLT
	// que não anuncia o endereço de gerência no LLDP).
	remote = cmp.Or(remote, string(p.RemoteDNS), rip, deviceMAC(string(p.RemoteID)))
	if remote == "" {
		return model.Link{}, false
	}
	var ids []string
	if names[rip] == "" {
		for _, id := range []string{rip, deviceMAC(string(p.RemoteID)), strings.TrimSpace(string(p.RemoteDNS))} {
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return model.Link{
		A:         model.IfRef{Device: local, Interface: localPort},
		B:         model.IfRef{Device: remote, Interface: canonOrEmpty(func(n string) string { return normalize.CanonicalIfName(platforms[rip], n) }, rport)},
		Origins:   []model.Origin{model.OriginNetdisco},
		RemoteIDs: ids,
	}, true
}

// description: o name da porta (ifAlias), a não ser que só repita o nome da
// interface, como o observador do LibreNMS faz.
func description(p Port) string {
	d := strings.TrimSpace(string(p.Name))
	if d == string(p.Port) || d == string(p.Descr) {
		return ""
	}
	return d
}

func canonOrEmpty(canon func(string) string, n string) string {
	if n = strings.TrimSpace(n); n == "" {
		return ""
	}
	return canon(n)
}

// deviceMAC devolve o MAC do chassi na forma canônica (minúsculas, com
// dois-pontos), ou "" quando o Netdisco não o informa ou ele não é um MAC.
func deviceMAC(s string) string {
	hw, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return hw.String()
}

func isMAC(s string) bool {
	_, err := net.ParseMAC(s)
	return err == nil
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
