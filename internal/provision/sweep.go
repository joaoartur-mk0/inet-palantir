package provision

import (
	"cmp"
	"net/netip"
	"slices"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Missing é um device do NetBox pronto para provisionar (R7) que falta numa
// das ferramentas.
type Missing struct {
	NetBoxID int    `json:"netbox_id"`
	Name     string `json:"name"`
	LibreNMS bool   `json:"librenms,omitempty"` // falta no LibreNMS
	Netdisco bool   `json:"netdisco,omitempty"` // falta no Netdisco
}

// Sweep acha os devices do NetBox que o provisionamento ainda não levou às
// duas ferramentas (M4.9). O provision_device dos devices que o próprio
// Palantir cria ou atualiza nunca é disparado pelo webhook (R6): esta
// varredura, ao fim de cada ciclo completo, cobre esse caso e o de devices
// que só uma das ferramentas conhece. É pura: lê o NetBox e as observações
// do próprio ciclo e não chama nada.
//
// A identidade segue a do provisionamento: no LibreNMS, o librenms_id ou,
// sem ele, o IP primário como IP de gerência; no Netdisco, o netdisco_ip
// ou, sem ele, o IP primário, entre os IPs de gerência e de interface. Só
// devices active com os pré-requisitos (R7) entram; os outros viram
// pendência pelo próprio provision_device quando há evento.
func Sweep(nb []model.Device, libre, netdisco *model.Observation) []Missing {
	libreIDs := map[int]bool{}
	libreIPs := map[netip.Addr]bool{}
	if libre != nil {
		for _, d := range libre.Devices {
			if d.IDs.LibreNMS > 0 {
				libreIDs[d.IDs.LibreNMS] = true
			}
			if d.MgmtIP.IsValid() {
				libreIPs[d.MgmtIP] = true
			}
		}
	}
	ndIPs := map[netip.Addr]bool{}
	if netdisco != nil {
		for _, d := range netdisco.Devices {
			if d.MgmtIP.IsValid() {
				ndIPs[d.MgmtIP] = true
			}
		}
		for _, ip := range netdisco.IPs {
			ndIPs[ip.Address.Addr()] = true
		}
	}
	var out []Missing
	for _, d := range nb {
		if d.IDs.NetBox <= 0 || d.Status != StatusActive || len(Prerequisites(d)) > 0 {
			continue
		}
		var inLibre bool
		if d.IDs.LibreNMS > 0 {
			inLibre = libreIDs[d.IDs.LibreNMS]
		} else {
			inLibre = libreIPs[d.MgmtIP]
		}
		inND := ndIPs[cmp.Or(d.IDs.NetdiscoIP, d.MgmtIP)]
		if inLibre && inND {
			continue
		}
		out = append(out, Missing{NetBoxID: d.IDs.NetBox, Name: d.Name, LibreNMS: !inLibre, Netdisco: !inND})
	}
	slices.SortFunc(out, func(a, b Missing) int { return cmp.Compare(a.NetBoxID, b.NetBoxID) })
	return out
}
