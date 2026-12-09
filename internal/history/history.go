// Package history exporta o estado observado em YAML estável para um
// repositório Git local (M6.4): a cada ciclo completo, um commit com o que
// mudou, para o NOC ver com git log -p.
//
// O YAML tem ordem fixa e deixa de fora o que muda sem mudança real na rede
// (estado operacional, velocidade, ifIndex, horários, origem de cada campo):
// o diff entre dois ciclos mostra só configuração, enlaces e caminhos de
// VLAN. Nenhum campo de credencial entra (R10).
package history

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// Arquivos da árvore.
const (
	DevicesDir = "devices"
	LinksFile  = "links.yaml"
	VLANsFile  = "vlans.yaml"
	noSite     = "sem-site"
)

// Input é o que um ciclo completo observou.
type Input struct {
	View  *model.View
	Paths []vlanpath.Path
	// Names leva o nome do device na visão ao nome no NetBox
	// (importer.Result.Devices); sem entrada, fica o nome da visão.
	Names map[string]string
	// Sites: site de cada device do NetBox, pelo nome no NetBox.
	Sites map[string]string
}

// Snapshot é a árvore de arquivos de um ciclo.
type Snapshot struct {
	// Files: caminho relativo (com /) -> conteúdo.
	Files map[string][]byte
	// Keep: arquivos de device (só o nome, <DEVICE>.yaml) que ficam como
	// estão no repositório: o device falhou na leitura (R11) e o arquivo
	// novo sairia vazio.
	Keep []string
}

type deviceDoc struct {
	Name       string     `yaml:"name"`
	Site       string     `yaml:"site,omitempty"`
	Role       string     `yaml:"role,omitempty"`
	Platform   string     `yaml:"platform,omitempty"`
	Vendor     string     `yaml:"vendor,omitempty"`
	Model      string     `yaml:"model,omitempty"`
	Serial     string     `yaml:"serial,omitempty"`
	Version    string     `yaml:"version,omitempty"`
	MgmtIP     string     `yaml:"mgmt_ip,omitempty"`
	Interfaces []ifaceDoc `yaml:"interfaces,omitempty"`
}

type ifaceDoc struct {
	Name        string   `yaml:"name"`
	Type        string   `yaml:"type,omitempty"`
	Description string   `yaml:"description,omitempty"`
	Admin       string   `yaml:"admin,omitempty"` // up ou down
	Mode        string   `yaml:"mode,omitempty"`
	Native      *uint16  `yaml:"native_vlan,omitempty"`
	Tagged      []uint16 `yaml:"tagged_vlans,flow,omitempty"`
	Parent      string   `yaml:"parent,omitempty"`
	MTU         int      `yaml:"mtu,omitempty"`
	MAC         string   `yaml:"mac,omitempty"`
	IPs         []string `yaml:"ips,flow,omitempty"`
}

type linkDoc struct {
	A         string `yaml:"a"`
	B         string `yaml:"b"`
	Source    string `yaml:"source,omitempty"`
	BothSides bool   `yaml:"both_sides"`
}

type vlanDoc struct {
	VLAN      uint16   `yaml:"vlan"`
	Name      string   `yaml:"name,omitempty"`
	Status    string   `yaml:"status"`
	Origins   []string `yaml:"origins,omitempty"`
	Hops      []string `yaml:"hops,omitempty"`
	Unreached []string `yaml:"unreached,flow,omitempty"`
	Loop      bool     `yaml:"loop,omitempty"`
	Reasons   []string `yaml:"reasons,omitempty"`
}

var unsafePath = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// pathPart deixa um nome seguro como diretório ou arquivo: nada de /, ..
// ou nome vazio.
func pathPart(s, empty string) string {
	s = strings.Trim(unsafePath.ReplaceAllString(s, "_"), "._")
	if s == "" {
		return empty
	}
	return s
}

// DeviceFile é o caminho do arquivo de um device.
func DeviceFile(site, name string) string {
	return DevicesDir + "/" + pathPart(site, noSite) + "/" + pathPart(name, "sem-nome") + ".yaml"
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func up(b *bool) string {
	switch {
	case b == nil:
		return ""
	case *b:
		return "up"
	}
	return "down"
}

// Build monta a árvore do ciclo. A saída depende só do conteúdo, não da
// ordem da visão.
func Build(in Input) (Snapshot, error) {
	v := in.View
	if v == nil {
		v = &model.View{}
	}
	name := func(d string) string {
		if n, ok := in.Names[d]; ok && n != "" {
			return n
		}
		return d
	}
	s := Snapshot{Files: map[string][]byte{}}
	failed := map[string]bool{}
	for _, f := range v.Failures {
		failed[f.Device] = true
		s.Keep = append(s.Keep, pathPart(name(f.Device), "sem-nome")+".yaml")
	}
	slices.Sort(s.Keep)
	s.Keep = slices.Compact(s.Keep)
	ips := map[model.IfRef][]string{}
	for _, ip := range v.IPs {
		k := model.IfRef{Device: ip.Device, Interface: ip.Interface}
		ips[k] = append(ips[k], ip.Address.String())
	}
	ifaces := map[string][]ifaceDoc{}
	for _, it := range v.Interfaces {
		d := ifaceDoc{Name: it.Name, Type: it.Type, Description: it.Description, Admin: up(it.AdminUp), Mode: string(it.Mode),
			Native: it.NativeVLAN, Parent: it.Parent, MTU: it.MTU, MAC: strings.ToLower(it.MAC)}
		if len(it.TaggedVLANs) > 0 {
			d.Tagged = slices.Sorted(slices.Values(it.TaggedVLANs))
			d.Tagged = slices.Compact(d.Tagged)
		}
		if a := ips[model.IfRef{Device: it.Device, Interface: it.Name}]; len(a) > 0 {
			d.IPs = slices.Compact(slices.Sorted(slices.Values(a)))
		}
		ifaces[it.Device] = append(ifaces[it.Device], d)
	}

	devs := slices.Clone(v.Devices)
	slices.SortFunc(devs, func(a, b model.Device) int { return cmp.Compare(a.Name, b.Name) })
	for _, dev := range devs {
		n := name(dev.Name)
		if failed[dev.Name] {
			continue
		}
		site := cmp.Or(in.Sites[n], dev.Site)
		doc := deviceDoc{Name: n, Site: site, Role: dev.Role, Platform: dev.Platform, Vendor: dev.Vendor, Model: dev.Model,
			Serial: dev.Serial, Version: dev.Version, Interfaces: ifaces[dev.Name]}
		if dev.MgmtIP.IsValid() {
			doc.MgmtIP = dev.MgmtIP.String()
		}
		slices.SortFunc(doc.Interfaces, func(a, b ifaceDoc) int { return cmp.Compare(a.Name, b.Name) })
		raw, err := encode(doc)
		if err != nil {
			return Snapshot{}, fmt.Errorf("device %s: %w", n, err)
		}
		// Nomes que ficam iguais depois de limpos não se sobrescrevem: o
		// segundo (na ordem dos nomes) ganha um sufixo.
		file := DeviceFile(site, n)
		for i := 2; s.Files[file] != nil; i++ {
			file = DeviceFile(site, fmt.Sprintf("%s_%d", n, i))
		}
		s.Files[file] = raw
	}
	end := func(r model.IfRef) string { return name(r.Device) + " " + r.Interface }
	links := map[string]linkDoc{}
	for _, l := range v.Links {
		a, b := end(l.A), end(l.B)
		if b < a {
			a, b = b, a
		}
		k := a + "~" + b
		d := links[k]
		d.A, d.B = a, b
		// A mesma ligação vista com origens diferentes: a menor, para a
		// saída não depender da ordem da visão.
		if src := string(l.Source); src != "" && (d.Source == "" || src < d.Source) {
			d.Source = src
		}
		d.BothSides = d.BothSides || l.BothSides
		links[k] = d
	}
	linkDocs := make([]linkDoc, 0, len(links))
	for _, k := range slices.Sorted(maps.Keys(links)) {
		linkDocs = append(linkDocs, links[k])
	}
	raw, err := encode(linkDocs)
	if err != nil {
		return Snapshot{}, fmt.Errorf("enlaces: %w", err)
	}
	s.Files[LinksFile] = raw

	vlanDocs := make([]vlanDoc, 0, len(in.Paths))
	for _, p := range in.Paths {
		d := vlanDoc{VLAN: p.VLAN, Name: p.Name, Status: string(p.Status), Loop: p.Loop, Reasons: p.Reasons}
		for _, o := range p.Origins {
			d.Origins = append(d.Origins, strings.TrimSpace(name(o.Device)+" "+o.Interface)+" ("+string(o.Kind)+")")
		}
		slices.Sort(d.Origins)
		for _, h := range p.Hops {
			tag := "tagged"
			if !h.Tagged {
				tag = "sem tag"
			}
			if h.Unverified {
				tag += ", não verificado"
			}
			d.Hops = append(d.Hops, fmt.Sprintf("%s %s -> %s %s (%s)", name(h.From), h.OutIf, name(h.Device), h.InIf, tag))
		}
		for _, u := range p.Unreached {
			d.Unreached = append(d.Unreached, name(u))
		}
		slices.Sort(d.Unreached)
		vlanDocs = append(vlanDocs, d)
	}
	slices.SortFunc(vlanDocs, func(a, b vlanDoc) int { return cmp.Compare(a.VLAN, b.VLAN) })
	if raw, err = encode(vlanDocs); err != nil {
		return Snapshot{}, fmt.Errorf("vlans: %w", err)
	}
	s.Files[VLANsFile] = raw
	return s, nil
}

// Summary conta o que mudou entre dois ciclos.
type Summary struct {
	Devices, Links, VLANs int
}

// Empty: nada mudou.
func (s Summary) Empty() bool { return s == Summary{} }

// Message é a mensagem do commit.
func (s Summary) Message(runID int64) string {
	head := "ciclo"
	if runID > 0 {
		head = fmt.Sprintf("ciclo %d", runID)
	}
	return fmt.Sprintf("%s: %d devices, %d enlaces e %d VLANs alterados", head, s.Devices, s.Links, s.VLANs)
}

// Diff compara a árvore anterior (old, como lida do repositório) com a nova.
// Arquivos de device mantidos (keep) não contam.
func Diff(old map[string][]byte, cur Snapshot) Summary {
	var s Summary
	keep := map[string]bool{}
	for _, k := range cur.Keep {
		keep[k] = true
	}
	// Por nome do arquivo: device que mudou de site conta uma vez.
	devices := func(files map[string][]byte) map[string][]byte {
		m := map[string][]byte{}
		for p, raw := range files {
			if strings.HasPrefix(p, DevicesDir+"/") {
				m[p[strings.LastIndex(p, "/")+1:]] = raw
			}
		}
		return m
	}
	a, b := devices(old), devices(cur.Files)
	for n, raw := range b {
		if !bytes.Equal(a[n], raw) {
			s.Devices++
		}
	}
	for n := range a {
		if _, ok := b[n]; !ok && !keep[n] {
			s.Devices++
		}
	}
	s.Links = diffEntries[linkDoc](old[LinksFile], cur.Files[LinksFile], func(d linkDoc) string { return d.A + "~" + d.B })
	s.VLANs = diffEntries[vlanDoc](old[VLANsFile], cur.Files[VLANsFile], func(d vlanDoc) string { return fmt.Sprint(d.VLAN) })
	return s
}

// diffEntries conta as entradas novas, removidas ou alteradas de uma lista.
// Arquivo anterior ilegível conta como vazio.
func diffEntries[T any](oldRaw, newRaw []byte, key func(T) string) int {
	index := func(raw []byte) map[string]T {
		var list []T
		_ = yaml.Unmarshal(raw, &list)
		m := make(map[string]T, len(list))
		for _, e := range list {
			m[key(e)] = e
		}
		return m
	}
	a, b := index(oldRaw), index(newRaw)
	n := 0
	for k, e := range b {
		if o, ok := a[k]; !ok || !reflect.DeepEqual(o, e) {
			n++
		}
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			n++
		}
	}
	return n
}
