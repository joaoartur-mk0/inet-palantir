// Package portal entrega ao ciclo de importação e reconcile os devices
// cadastrados pelo portal (M4.8), como a fonte "portal".
//
// Um cadastro é uma declaração, não uma observação: ele só entra na visão
// quando nenhuma fonte observada (Netdisco, LibreNMS) enxerga o IP de
// gerência. Quando alguma enxerga, vale o que ela informa (ADR 0006) e o
// cadastro contribui só com o que nenhuma fonte informa: site e role
// escolhidos, perfil de credencial e a tag monitorar (se escolhida), na
// criação.
package portal

import (
	"net/netip"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

// MgmtInterface é a interface criada para o IP de gerência de um device
// que só o portal conhece: a mesma que o importer usa quando nenhuma fonte
// informa o IP de gerência numa interface.
const MgmtInterface = importer.MgmtInterface

// Device é um cadastro ativo do portal.
type Device struct {
	IP                                netip.Addr
	Name, Platform, Model, Site, Role string
	Profile, Description, By          string
	// Unmonitored: o cadastro escolheu não levar o device ao LibreNMS e
	// ao Netdisco (sem a tag monitorar, M4.11).
	Unmonitored bool
}

// DefaultName é o nome do device cadastrado sem nome: o IP com hífens
// (DEV-10-0-0-1). Como todo nome, não muda depois de criado (R5).
func DefaultName(ip netip.Addr) string {
	return "DEV-" + strings.ToUpper(strings.NewReplacer(".", "-", ":", "-").Replace(ip.String()))
}

func (d Device) name() string {
	if n := strings.TrimSpace(d.Name); n != "" {
		return n
	}
	return DefaultName(d.IP)
}

// Observation monta a observação da fonte portal com os cadastros cujo IP
// nenhuma das observações others enxerga (como IP de gerência ou em
// qualquer interface). Esses devices ganham a interface MgmtInterface com o
// IP, para o primário poder ser gravado. nil quando não sobra nenhum.
func Observation(devs []Device, others []*model.Observation, at time.Time) *model.Observation {
	seen := map[netip.Addr]bool{}
	for _, o := range others {
		for _, d := range o.Devices {
			if d.MgmtIP.IsValid() {
				seen[d.MgmtIP] = true
			}
		}
		for _, ip := range o.IPs {
			seen[ip.Address.Addr()] = true
		}
	}
	obs := &model.Observation{Source: model.OriginPortal, At: at}
	for _, d := range devs {
		if !d.IP.IsValid() || seen[d.IP] {
			continue
		}
		seen[d.IP] = true // dois cadastros com o mesmo IP não chegam aqui (índice único)
		name := d.name()
		ifName := normalize.CanonicalIfName(d.Platform, MgmtInterface)
		obs.Devices = append(obs.Devices, model.Device{
			Name: name, Platform: d.Platform, Model: d.Model, MgmtIP: d.IP, Origin: model.OriginPortal,
		})
		obs.Interfaces = append(obs.Interfaces, model.Interface{Device: name, Name: ifName, Type: "propVirtual", Description: importer.MgmtDescription})
		obs.IPs = append(obs.IPs, model.IPAddr{
			Device: name, Interface: ifName, Address: netip.PrefixFrom(d.IP, d.IP.BitLen()), Origin: model.OriginPortal,
		})
	}
	if len(obs.Devices) == 0 {
		return nil
	}
	return obs
}

// Declared devolve o que os cadastros declaram, por IP de gerência, para a
// criação do device no importer.
func Declared(devs []Device) map[netip.Addr]importer.Declared {
	out := make(map[netip.Addr]importer.Declared, len(devs))
	for _, d := range devs {
		if d.IP.IsValid() {
			out[d.IP] = importer.Declared{Site: d.Site, Role: d.Role, Profile: d.Profile, Description: d.Description, By: d.By,
				Unmonitored: d.Unmonitored}
		}
	}
	return out
}
