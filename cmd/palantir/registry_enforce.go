package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Pendências dos campos do portal que o ciclo não consegue desfazer.
const (
	// pendingOwnedRef: o valor do cadastro (site, role, platform, modelo)
	// não existe no cadastro base do NetBox.
	pendingOwnedRef = "cadastro_valor_fora_do_netbox"
	// pendingOwnedIP: o IP de gerência do cadastro não existe como IP do
	// device no NetBox, então não pode voltar a ser o primário.
	pendingOwnedIP = "cadastro_ip_fora_do_netbox"
)

// reasonUndo é o motivo das mudanças que desfazem a edição direta no NetBox.
const reasonUndo = "campo do portal: edição direta no NetBox desfeita (ADR 0010)"

// statusActive é o status de volta de um device do cadastro que alguém pôs
// em decommissioning direto no NetBox (só a retirada pelo portal o faz).
const statusActive = "active"

// undo é o que enforceRegistry desfez num device do NetBox.
type undo struct {
	registryID int64
	netboxID   int
	device     string
	fields     []string
}

// enforceRegistry põe no plano do ciclo as mudanças que desfazem a edição
// direta no NetBox dos campos do portal (ADR 0010, R5): nome, IP de
// gerência, platform, site, role, modelo, descrição, status e a tag
// monitorar seguem o cadastro. Campo vazio no cadastro não é do portal.
// O campo que o plano já muda não entra (o lote recusaria a mudança
// dupla); o que não dá para desfazer vira pendência. A gravação segue o
// modo do ciclo (R2).
func enforceRegistry(owned []store.PortalDevice, nb *model.Intended, res *importer.Result) ([]undo, []importer.Unresolved) {
	byID := make(map[int]*model.Device, len(nb.Devices))
	for i := range nb.Devices {
		byID[nb.Devices[i].IDs.NetBox] = &nb.Devices[i]
	}
	planned := map[string]bool{}
	for _, c := range res.Plan.Changes {
		if c.Kind == model.KindDevice {
			planned[c.Key+"|"+c.Field] = true
		}
	}
	if res.Plan.Refs == nil {
		res.Plan.Refs = map[string]int{}
	}
	var (
		undos      []undo
		unresolved []importer.Unresolved
	)
	for _, r := range owned {
		if r.NetboxID == nil || r.DeletedAt.Valid {
			continue
		}
		d := byID[int(*r.NetboxID)]
		if d == nil {
			continue
		}
		u := undo{registryID: r.ID, netboxID: d.IDs.NetBox, device: d.Name}
		set := func(field, from, to string) {
			if planned[d.Name+"|"+field] {
				return
			}
			res.Plan.Changes = append(res.Plan.Changes, model.Change{Kind: model.KindDevice, Op: model.OpUpdate, Key: d.Name,
				ObjectID: d.IDs.NetBox, Field: field, From: from, To: to, Origin: model.OriginPortal, Reason: reasonUndo})
			res.Rows = append(res.Rows, importer.Row{Sheet: importer.SheetDevices, Object: d.Name, Field: field, NetBox: from,
				Chosen: to, Reason: reasonUndo, Action: importer.ActionUpdate})
			u.fields = append(u.fields, field)
		}
		missing := func(what, value string) {
			unresolved = append(unresolved, importer.Unresolved{Kind: pendingOwnedRef, Key: d.Name + "|" + what,
				Detail: fmt.Sprintf("o cadastro #%d pede %s %q para o device %s, mas o NetBox não tem esse valor: crie-o no NetBox ou corrija o cadastro", r.ID, what, value, d.Name)})
		}

		if name := str(r.Name); name != "" && name != d.Name {
			set(model.FieldName, d.Name, name)
		}
		ref := func(field, what string, items []model.CatalogItem, slug, current string, same func(model.CatalogItem) bool) {
			if slug == "" {
				return
			}
			it, ok := catalogItem(items, slug)
			if !ok {
				missing(what, slug)
				return
			}
			if same(it) {
				return
			}
			res.Plan.Refs[model.RefKey(refKind(field), it.Slug)] = it.ID
			set(field, current, it.Slug)
		}
		ref(model.FieldSite, "o site", nb.Catalog.Sites, str(r.Site), d.Site, func(it model.CatalogItem) bool { return it.Name == d.Site || it.Slug == d.Site })
		ref(model.FieldRole, "a role", nb.Catalog.Roles, str(r.Role), d.Role, func(it model.CatalogItem) bool { return it.Name == d.Role || it.Slug == d.Role })
		ref(model.FieldPlatform, "a platform", nb.Catalog.Platforms, str(r.Platform), d.Platform, func(it model.CatalogItem) bool { return it.Slug == d.Platform })
		if m := str(r.Model); m != "" && !importer.SameModel(m, d.Model) {
			i := slices.IndexFunc(nb.Catalog.DeviceTypes, func(it model.CatalogItem) bool { return importer.SameModel(it.Name, m) || it.Slug == m })
			if i < 0 {
				missing("o modelo", m)
			} else {
				it := nb.Catalog.DeviceTypes[i]
				res.Plan.Refs[model.RefKey(model.KindDeviceType, it.Slug)] = it.ID
				set(model.FieldDeviceType, d.Model, it.Slug)
			}
		}
		if desc := str(r.Description); desc != "" && desc != d.Description {
			set(model.FieldDescription, d.Description, desc)
		}
		if tags, changed := monitorTags(d.Tags, r.Monitored); changed {
			for _, t := range tags {
				if it, ok := catalogItem(nb.Catalog.Tags, t); ok {
					res.Plan.Refs[model.RefKey(model.KindTag, t)] = it.ID
				}
			}
			set(model.FieldTags, strings.Join(d.Tags, ","), strings.Join(tags, ","))
		}
		switch {
		case r.RetiredAt.Valid && d.Status != provision.StatusDecommissioning:
			set(model.FieldStatus, d.Status, provision.StatusDecommissioning)
		case !r.RetiredAt.Valid && d.Status == provision.StatusDecommissioning:
			set(model.FieldStatus, d.Status, statusActive)
		}
		if d.MgmtIP != r.MgmtIp && !planned[d.Name+"|"+model.FieldPrimaryIP] {
			if ip, ok := deviceIP(nb, d.Name, r.MgmtIp); ok {
				res.Plan.Refs[model.RefKey(model.KindIP, ip.Address.String())] = ip.NetBoxID
				set(model.FieldPrimaryIP, addrOrEmpty(d.MgmtIP), ip.Address.String())
			} else {
				unresolved = append(unresolved, importer.Unresolved{Kind: pendingOwnedIP, Key: d.Name,
					Detail: fmt.Sprintf("o cadastro #%d tem o IP de gerência %s, mas o device %s não tem esse IP no NetBox (o primário é %s): atribua o IP a uma interface do device ou corrija o cadastro",
						r.ID, r.MgmtIp, d.Name, addrOrEmpty(d.MgmtIP))})
			}
		}
		if len(u.fields) > 0 {
			undos = append(undos, u)
		}
	}
	return undos, unresolved
}

// refKind é o tipo da referência de um campo no plano (site e role usam o
// próprio nome do campo, como no writer).
func refKind(field string) string {
	if field == model.FieldPlatform {
		return model.KindPlatform
	}
	return field
}

// monitorTags devolve as tags do device com a monitorar posta ou tirada
// conforme o cadastro, mantendo as outras, e se mudou.
func monitorTags(tags []string, monitored bool) ([]string, bool) {
	has := slices.Contains(tags, model.TagMonitor)
	if has == monitored {
		return tags, false
	}
	out := slices.DeleteFunc(slices.Clone(tags), func(t string) bool { return t == model.TagMonitor })
	if monitored {
		out = append(out, model.TagMonitor)
	}
	slices.Sort(out)
	return out, true
}

// deviceIP é o IP do device no NetBox com o endereço dado.
func deviceIP(nb *model.Intended, device string, addr netip.Addr) (model.IPAddr, bool) {
	for _, ip := range nb.IPs {
		if ip.Device == device && ip.NetBoxID > 0 && ip.Address.Addr().Unmap() == addr {
			return ip, true
		}
	}
	return model.IPAddr{}, false
}

func addrOrEmpty(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

// journalUndos registra no journal de cada device o que foi desfeito,
// quando todas as mudanças dele foram gravadas.
func journalUndos(ctx context.Context, undos []undo, applied model.ApplyResult, journal portalJournal, log *slog.Logger) {
	done := map[string]bool{}
	for _, c := range applied.Applied {
		if c.Kind == model.KindDevice && c.Origin == model.OriginPortal && c.Reason == reasonUndo {
			done[fmt.Sprintf("%d|%s", c.ObjectID, c.Field)] = true
		}
	}
	for _, u := range undos {
		if !slices.ContainsFunc(u.fields, func(f string) bool { return done[fmt.Sprintf("%d|%s", u.netboxID, f)] }) {
			continue
		}
		var fields []string
		for _, f := range u.fields {
			if done[fmt.Sprintf("%d|%s", u.netboxID, f)] {
				fields = append(fields, f)
			}
		}
		msg := fmt.Sprintf("Edição direta no NetBox desfeita pelo Palantir: %s seguem o cadastro #%d (ADR 0010). Altere pelo portal.",
			strings.Join(fields, ", "), u.registryID)
		if err := journal(ctx, u.netboxID, netbox.JournalWarning, msg, model.Apply); err != nil {
			log.WarnContext(ctx, "journal do campo do portal desfeito", "device", u.device, "erro", err.Error())
		}
		log.InfoContext(ctx, "edição direta no netbox desfeita", "device", u.device, "cadastro", u.registryID, "campos", strings.Join(fields, ","))
	}
}
