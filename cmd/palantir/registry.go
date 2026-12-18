package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Pendências do cadastro como fonte (ADR 0010).
const (
	// pendingAdoptNoIP: device do NetBox fora do cadastro e sem IP
	// primário; sem IP de gerência ele não entra no cadastro sozinho.
	pendingAdoptNoIP = "import_netbox_sem_ip_para_cadastro"
	// pendingAdoptConflict: device do NetBox com o IP de outro cadastro já
	// ligado a outro device (duplicado no NetBox).
	pendingAdoptConflict = "import_netbox_ip_de_outro_cadastro"
)

// registryUser é o autor das mudanças que o ciclo faz no cadastro.
const registryUser = "palantir:ciclo"

// registryMassLoss: acima disto, com mais da metade dos cadastros ligados
// sumindo do NetBox de uma vez, a leitura é tratada como suspeita e nada
// é desligado (evita recriar a rede inteira por uma leitura errada).
const registryMassLoss = 5

// registrySync é o que a sincronização do cadastro fez.
type registrySync struct {
	adopted, linked, relinked, unlinked, baselined int
	unresolved                                     []importer.Unresolved
	// owned são os cadastros ligados com os campos do portal valendo,
	// depois da sincronização (para enforceRegistry e o importer).
	owned []store.PortalDevice
}

// syncRegistry põe o cadastro do Palantir em dia com o NetBox lido no
// ciclo completo, antes do planejamento (ADR 0010, R0 e R8):
//
//   - device do NetBox fora do cadastro é adotado (origem netbox, Monitorar
//     pela tag monitorar, saindo se estiver em decommissioning), com o perfil
//     de credenciais dele para a cópia única;
//   - cadastro sem vínculo cujo IP já é de um device do NetBox é ligado a ele;
//   - cadastro ligado a um device que sumiu do NetBox sem a exclusão pelo
//     portal perde o vínculo: volta a ser declarado e o ciclo o recria.
//
// Só mexe no banco do Palantir; o NetBox segue o modo do ciclo (R2).
func syncRegistry(ctx context.Context, db importStore, nb *model.Intended, log *slog.Logger) (registrySync, error) {
	var out registrySync
	linked, err := db.ListLinkedPortalDevices(ctx)
	if err != nil {
		return out, fmt.Errorf("ler os cadastros ligados ao netbox: %w", err)
	}
	active, err := db.ListActivePortalDevices(ctx)
	if err != nil {
		return out, fmt.Errorf("ler os cadastros ativos: %w", err)
	}
	deleting, err := db.ListDeletingPortalDevices(ctx)
	if err != nil {
		return out, fmt.Errorf("ler as exclusões em curso: %w", err)
	}
	leaving := make(map[int]bool, len(deleting))
	for _, r := range deleting {
		leaving[int(*r.NetboxID)] = true
	}
	inNetBox := make(map[int]*model.Device, len(nb.Devices))
	for i := range nb.Devices {
		if id := nb.Devices[i].IDs.NetBox; id > 0 {
			inNetBox[id] = &nb.Devices[i]
		}
	}

	// Ligados a um device que sumiu do NetBox (fora do portal).
	var gone []store.PortalDevice
	byNetBox := map[int]store.PortalDevice{}
	for _, r := range linked {
		id := int(*r.NetboxID)
		byNetBox[id] = r
		if _, ok := inNetBox[id]; !ok && !r.RetiredAt.Valid {
			gone = append(gone, r)
		}
	}
	if len(gone) > registryMassLoss && 2*len(gone) > len(linked) {
		log.ErrorContext(ctx, "leitura do netbox suspeita: mais da metade dos devices do cadastro sumiu; nenhum é recriado neste ciclo",
			"sumidos", len(gone), "ligados", len(linked))
		gone = nil
	}
	for _, r := range gone {
		if err := db.ClearPortalDeviceNetBoxID(ctx, r.ID); err != nil {
			return out, fmt.Errorf("desligar o cadastro %d do device %d do netbox: %w", r.ID, *r.NetboxID, err)
		}
		delete(byNetBox, int(*r.NetboxID))
		out.unlinked++
		log.WarnContext(ctx, "device do cadastro excluído do netbox fora do portal: será recriado (R8)",
			"cadastro", r.ID, "device", str(r.Name), "ip", r.MgmtIp.String(), "netbox_id", *r.NetboxID)
	}

	// Cadastros sem vínculo, por IP (os recém-desligados também).
	unlinkedByIP := map[netip.Addr]store.PortalDevice{}
	for _, r := range active {
		if r.NetboxID == nil || slices.ContainsFunc(gone, func(g store.PortalDevice) bool { return g.ID == r.ID }) {
			unlinkedByIP[r.MgmtIp] = r
		}
	}
	linkedIP := map[netip.Addr]int{}
	for id, r := range byNetBox {
		linkedIP[r.MgmtIp] = id
	}

	ids := make([]int, 0, len(inNetBox))
	for id := range inNetBox {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if _, ok := byNetBox[id]; ok || leaving[id] {
			// Ligado, ou excluído pelo portal com a cascata em curso: não
			// volta ao cadastro (R4).
			continue
		}
		d := inNetBox[id]
		switch {
		case !d.MgmtIP.IsValid():
			out.unresolved = append(out.unresolved, importer.Unresolved{Kind: pendingAdoptNoIP, Key: d.Name,
				Detail: fmt.Sprintf("o device %s (id %d) está no NetBox, mas não no cadastro do Palantir, e não tem IP primário: dê um IP primário a ele ou cadastre-o pelo portal", d.Name, id)})
			continue
		case linkedIP[d.MgmtIP] != 0:
			out.unresolved = append(out.unresolved, importer.Unresolved{Kind: pendingAdoptConflict, Key: d.Name,
				Detail: fmt.Sprintf("o device %s (id %d) do NetBox tem o IP %s, que no cadastro do Palantir é do device %d: um dos dois está duplicado no NetBox", d.Name, id, d.MgmtIP, linkedIP[d.MgmtIP])})
			continue
		}
		n32, err := int32Of(id)
		if err != nil {
			return out, err
		}
		if r, ok := unlinkedByIP[d.MgmtIP]; ok {
			// Declarado e já existente no NetBox com o IP: só liga.
			if err := db.SetPortalDeviceNetBoxID(ctx, store.SetPortalDeviceNetBoxIDParams{NetboxID: &n32, ID: r.ID}); err != nil {
				return out, fmt.Errorf("ligar o cadastro %d ao device %d do netbox: %w", r.ID, id, err)
			}
			delete(unlinkedByIP, d.MgmtIP)
			linkedIP[d.MgmtIP] = id
			if !r.OwnedAt.Valid {
				if err := baseline(ctx, db, r, d, nb.Catalog); err != nil {
					return out, err
				}
				out.baselined++
			}
			if slices.ContainsFunc(gone, func(g store.PortalDevice) bool { return g.ID == r.ID }) {
				out.relinked++
			} else {
				out.linked++
			}
			continue
		}
		row, err := db.CreateRegistryDevice(ctx, store.CreateRegistryDeviceParams{MgmtIp: d.MgmtIP, Name: nonEmpty(d.Name),
			Platform: nonEmpty(d.Platform), Model: nonEmpty(d.Model), Site: nonEmpty(slugByName(nb.Catalog.Sites, d.Site)),
			Role: nonEmpty(slugByName(nb.Catalog.Roles, d.Role)), Description: nonEmpty(d.Description),
			Monitored: slices.Contains(d.Tags, model.TagMonitor), Origin: originNetBox, NetboxID: &n32,
			CredentialProfile: nonEmpty(d.CredentialProfile), UserName: registryUser, Owned: true})
		if err != nil {
			return out, fmt.Errorf("adotar o device %s (id %d) do netbox no cadastro: %w", d.Name, id, err)
		}
		linkedIP[d.MgmtIP] = id
		out.adopted++
		if d.Status == provision.StatusDecommissioning {
			if _, err := db.RetirePortalDevice(ctx, store.RetirePortalDeviceParams{UserName: new(registryUser), ID: row.ID}); err != nil {
				return out, fmt.Errorf("marcar o cadastro %d como saindo: %w", row.ID, err)
			}
		}
		log.InfoContext(ctx, "device do netbox adotado no cadastro do palantir", "cadastro", row.ID, "device", d.Name, "netbox_id", id)
	}
	if out.relinked > 0 {
		// Religado (o IP já voltou ao NetBox por outro caminho): nada a recriar.
		out.unlinked -= out.relinked
	}
	// Ponto de partida dos campos do portal (ADR 0010): o cadastro ligado
	// que ainda não tem um toma os valores atuais do NetBox, para a
	// primeira execução não desfazer edições feitas quando o NetBox era a
	// fonte desses campos.
	for _, r := range byNetBox {
		if d := inNetBox[int(*r.NetboxID)]; d != nil && !r.OwnedAt.Valid {
			if err := baseline(ctx, db, r, d, nb.Catalog); err != nil {
				return out, err
			}
			out.baselined++
		}
	}
	out.owned, err = ownedRegistry(ctx, db, nb)
	return out, err
}

// ownedRegistry são os cadastros ligados a um device do snapshot com os
// campos do portal valendo (owned_at). O ciclo parcial (--device) também os
// usa: sem eles, o observado trocaria platform, modelo e IP primário de um
// device do cadastro (R5, ADR 0010).
func ownedRegistry(ctx context.Context, db importStore, nb *model.Intended) ([]store.PortalDevice, error) {
	all, err := db.ListLinkedPortalDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("ler os cadastros ligados ao netbox: %w", err)
	}
	inNetBox := make(map[int]bool, len(nb.Devices))
	for i := range nb.Devices {
		inNetBox[nb.Devices[i].IDs.NetBox] = true
	}
	var owned []store.PortalDevice
	for _, r := range all {
		if r.OwnedAt.Valid && inNetBox[int(*r.NetboxID)] {
			owned = append(owned, r)
		}
	}
	return owned, nil
}

// baseline grava no cadastro os valores atuais do device no NetBox, uma
// vez (owned_at). Device em decommissioning no NetBox entra saindo.
func baseline(ctx context.Context, db importStore, r store.PortalDevice, d *model.Device, cat model.Catalog) error {
	if _, err := db.SetPortalDeviceBaseline(ctx, store.SetPortalDeviceBaselineParams{Name: nonEmpty(d.Name),
		Platform: nonEmpty(d.Platform), Model: nonEmpty(d.Model), Site: nonEmpty(slugByName(cat.Sites, d.Site)),
		Role: nonEmpty(slugByName(cat.Roles, d.Role)), Description: nonEmpty(d.Description),
		Monitored: slices.Contains(d.Tags, model.TagMonitor), UserName: registryUser, ID: r.ID}); err != nil {
		return fmt.Errorf("ponto de partida do cadastro %d com o device %s do netbox: %w", r.ID, d.Name, err)
	}
	if d.Status == provision.StatusDecommissioning && !r.RetiredAt.Valid {
		if _, err := db.RetirePortalDevice(ctx, store.RetirePortalDeviceParams{UserName: new(registryUser), ID: r.ID}); err != nil {
			return fmt.Errorf("marcar o cadastro %d como saindo: %w", r.ID, err)
		}
	}
	return nil
}

// slugByName: o snapshot traz site e role pelo nome; o cadastro guarda o
// slug. Sem item no catálogo, fica o próprio valor.
func slugByName(items []model.CatalogItem, name string) string {
	for _, it := range items {
		if it.Name == name || it.Slug == name {
			return it.Slug
		}
	}
	return name
}

// catalogItem é o item do catálogo pelo slug.
func catalogItem(items []model.CatalogItem, slug string) (model.CatalogItem, bool) {
	i := slices.IndexFunc(items, func(it model.CatalogItem) bool { return it.Slug == slug })
	if i < 0 {
		return model.CatalogItem{}, false
	}
	return items[i], true
}

// registryGuard é o provision.RegistryGuard sobre o banco do Palantir.
type registryGuard struct{ q *store.Queries }

var _ provision.RegistryGuard = registryGuard{}

func (g registryGuard) Registered(ctx context.Context, netboxID int, ip netip.Addr) (bool, error) {
	p := store.RegistryHasDeviceParams{}
	if id, err := int32Of(netboxID); err == nil {
		p.NetboxID = &id
	}
	if ip.IsValid() {
		p.Ip = &ip
	}
	if p.NetboxID == nil && p.Ip == nil {
		return false, nil
	}
	return g.q.RegistryHasDevice(ctx, p)
}

func (g registryGuard) Deleting(ctx context.Context, netboxID int) (bool, error) {
	id, err := int32Of(netboxID)
	if err != nil {
		return false, nil
	}
	return g.q.RegistryDeleting(ctx, id)
}
