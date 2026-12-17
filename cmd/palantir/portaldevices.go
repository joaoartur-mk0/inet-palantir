package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// triggerPortalDevice é o gatilho do ciclo do cadastro pelo portal (M4.8).
const triggerPortalDevice = "cadastro-portal"

// deviceDecommissioning é o status do device retirado pelo portal (R4).
const deviceDecommissioning = "decommissioning"

// Tamanhos máximos dos campos, os mesmos do NetBox.
const (
	maxDeviceName  = 64
	maxDeviceModel = 100
	maxDeviceDesc  = 200
)

// registryStore é o que o cadastro do portal lê e grava no banco.
type registryStore interface {
	ListPortalDevices(ctx context.Context) ([]store.PortalDevice, error)
	GetPortalDevice(ctx context.Context, id int64) (store.PortalDevice, error)
	CreatePortalDevice(ctx context.Context, arg store.CreatePortalDeviceParams) (store.PortalDevice, error)
	UpdatePortalDevice(ctx context.Context, arg store.UpdatePortalDeviceParams) (store.PortalDevice, error)
	SetPortalDeviceNetBoxID(ctx context.Context, arg store.SetPortalDeviceNetBoxIDParams) error
	RetirePortalDevice(ctx context.Context, arg store.RetirePortalDeviceParams) (store.PortalDevice, error)
}

// registry é o portal.DeviceManager do serve (M4.8). Toda gravação fora do
// Palantir usa modes.approve_pending (R2); nada é apagado (R4).
type registry struct {
	db   registryStore
	mode model.Mode
	// modeFn, se não for nil, lê modes.approve_pending a cada operação
	// (configuração no banco, M4.10).
	modeFn func() model.Mode
	log    *slog.Logger
	// creds são as credenciais por device (nil: sem a chave mestra, o
	// cadastro não grava credencial).
	creds deviceCreds
	// enqueue põe o provisionamento do device do NetBox na fila (nil: o
	// reconcile o leva).
	enqueue func(ctx context.Context, netboxID int) (bool, error)
	// catalog lê sites, roles e platforms do NetBox.
	catalog func(ctx context.Context) (model.Catalog, error)
	// existing devolve os devices do NetBox que já têm o IP; named, os
	// que já têm o nome.
	existing func(ctx context.Context, ip netip.Addr) ([]int, error)
	named    func(ctx context.Context, name string) ([]int, error)
	// device lê um device do NetBox pelo id (nil se não existe).
	device func(ctx context.Context, id int) (*model.Device, error)
	// cycle roda o ciclo da importação só do IP; extra é o cadastro ainda
	// não gravado (dry-run).
	cycle func(ctx context.Context, ip string, extra []portalsrc.Device, mode model.Mode) (*cycleResult, error)
	// apply grava um plano no NetBox; journal registra no device.
	apply   func(ctx context.Context, plan model.Plan, mode model.Mode) (model.ApplyResult, error)
	journal func(ctx context.Context, deviceID int, msg string, mode model.Mode) error
	// cascade exclui em cascata (nil: exclusão desligada, sem o
	// provisionamento).
	cascade *cascader
	// lock pega a trava dos ciclos (nil: sem trava). A edição de um device
	// já criado a segura da leitura do NetBox até a gravação: um ciclo que
	// leu o cadastro antes dela desfaria a edição.
	lock func(ctx context.Context) (release func(), err error)
}

var _ portal.DeviceManager = (*registry)(nil)

// live devolve uma cópia com o modo vigente: a operação inteira usa o mesmo
// modo, mesmo que ele mude no meio.
func (g *registry) live() *registry {
	if g.modeFn == nil {
		return g
	}
	c := *g
	c.mode = g.modeFn()
	return &c
}

func (g *registry) List(ctx context.Context) ([]portal.DeviceRow, error) {
	rows, err := g.db.ListPortalDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("listar devices do portal: %w", err)
	}
	out := make([]portal.DeviceRow, 0, len(rows))
	for _, r := range rows {
		row, err := g.withStored(ctx, deviceRow(r))
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// withStored põe na linha as credenciais guardadas, sem os segredos.
func (g *registry) withStored(ctx context.Context, row portal.DeviceRow) (portal.DeviceRow, error) {
	sum, err := g.storedCreds(ctx, row.ID)
	if err != nil {
		return row, err
	}
	row.Stored = storedProfile(sum)
	return row, nil
}

func (g *registry) Get(ctx context.Context, id int64) (portal.DeviceRow, error) {
	r, err := g.row(ctx, id)
	if err != nil {
		return portal.DeviceRow{}, err
	}
	return g.withStored(ctx, deviceRow(r))
}

func (g *registry) row(ctx context.Context, id int64) (store.PortalDevice, error) {
	r, err := g.db.GetPortalDevice(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, decisionErr(http.StatusNotFound, "cadastro #%d não existe", id)
	}
	if err != nil {
		return r, fmt.Errorf("ler o cadastro #%d: %w", id, err)
	}
	return r, nil
}

// deviceRow converte a linha do banco para a página.
func deviceRow(r store.PortalDevice) portal.DeviceRow {
	row := portal.DeviceRow{
		ID: r.ID,
		DeviceInput: portal.DeviceInput{IP: r.MgmtIp.String(), Name: str(r.Name), Platform: str(r.Platform), Model: str(r.Model),
			Site: str(r.Site), Role: str(r.Role), Description: str(r.Description), Monitored: r.Monitored},
		CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, RetiredBy: str(r.RetiredBy), UpdatedAt: r.UpdatedAt,
		State: portal.DeviceStatePending, Label: deviceLabel(r), Origin: r.Origin,
	}
	if r.NetboxID != nil {
		row.NetBoxID = int(*r.NetboxID)
		row.State = portal.DeviceStateCreated
	}
	if r.RetiredAt.Valid {
		row.State = portal.DeviceStateRetired
	}
	return row
}

func (g *registry) Choices(ctx context.Context) (portal.DeviceChoices, error) {
	cat, err := g.catalog(ctx)
	if err != nil {
		return portal.DeviceChoices{}, fmt.Errorf("cadastro base do netbox: %w", err)
	}
	conv := func(items []model.CatalogItem) []portal.Choice {
		out := make([]portal.Choice, 0, len(items))
		for _, it := range items {
			out = append(out, portal.Choice{Slug: it.Slug, Name: it.Name})
		}
		return out
	}
	return portal.DeviceChoices{Sites: conv(cat.Sites), Roles: conv(cat.Roles), Platforms: model.KnownPlatforms()}, nil
}

// validated é o formulário conferido.
type validated struct {
	ip                                             netip.Addr
	name, platform, model, site, role, description string
	monitored                                      bool
}

func (v validated) device(user string) portalsrc.Device {
	return portalsrc.Device{IP: v.ip, Name: v.name, Platform: v.platform, Model: v.model, Site: v.site, Role: v.role,
		Description: v.description, By: user, Unmonitored: !v.monitored}
}

// label é o nome do device do cadastro: o informado ou o derivado do IP.
func (v validated) label() string {
	if v.name != "" {
		return v.name
	}
	return portalsrc.DefaultName(v.ip)
}

// validate confere o formulário: IP, platform conhecida e site e role que
// existem no NetBox. As credenciais são conferidas em planDeviceCreds.
func (g *registry) validate(ctx context.Context, in portal.DeviceInput) (validated, error) {
	v := validated{name: strings.TrimSpace(in.Name), platform: strings.TrimSpace(in.Platform), model: strings.TrimSpace(in.Model),
		site: strings.TrimSpace(in.Site), role: strings.TrimSpace(in.Role),
		description: strings.TrimSpace(in.Description), monitored: in.Monitored}
	ip, err := netip.ParseAddr(strings.TrimSpace(in.IP))
	switch {
	case strings.TrimSpace(in.IP) == "":
		return v, decisionErr(http.StatusBadRequest, "informe o IP de gerência")
	case err != nil || ip.Zone() != "":
		return v, decisionErr(http.StatusBadRequest, "IP de gerência inválido: %q", in.IP)
	case ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast():
		return v, decisionErr(http.StatusBadRequest, "IP de gerência %s não serve para um device", ip)
	}
	v.ip = ip.Unmap()
	switch {
	case utf8.RuneCountInString(v.name) > maxDeviceName:
		return v, decisionErr(http.StatusBadRequest, "nome com mais de %d caracteres", maxDeviceName)
	case utf8.RuneCountInString(v.model) > maxDeviceModel:
		return v, decisionErr(http.StatusBadRequest, "modelo com mais de %d caracteres", maxDeviceModel)
	case utf8.RuneCountInString(v.description) > maxDeviceDesc:
		return v, decisionErr(http.StatusBadRequest, "descrição com mais de %d caracteres", maxDeviceDesc)
	case v.platform == "":
		return v, decisionErr(http.StatusBadRequest, "escolha a platform: sem ela o device não é provisionado no LibreNMS e no Netdisco (R7)")
	case !slices.Contains(model.KnownPlatforms(), v.platform):
		return v, decisionErr(http.StatusBadRequest, "platform %q desconhecida", v.platform)
	}
	if v.site == "" && v.role == "" {
		return v, nil
	}
	cat, err := g.catalog(ctx)
	if err != nil {
		return v, fmt.Errorf("cadastro base do netbox: %w", err)
	}
	if v.site != "" && !hasSlug(cat.Sites, v.site) {
		return v, decisionErr(http.StatusBadRequest, "site %q não existe no NetBox", v.site)
	}
	if v.role != "" && !hasSlug(cat.Roles, v.role) {
		return v, decisionErr(http.StatusBadRequest, "role %q não existe no NetBox", v.role)
	}
	return v, nil
}

func hasSlug(items []model.CatalogItem, slug string) bool {
	return slices.ContainsFunc(items, func(i model.CatalogItem) bool { return i.Slug == slug })
}

// notInNetBox: 409 se o IP ou o nome já estão num device do NetBox. O
// Palantir não cria outro (R3), e um nome repetido faria a importação
// casar com o device errado; o existente segue o observado (R5).
func (g *registry) notInNetBox(ctx context.Context, v validated) error {
	ids, err := g.existing(ctx, v.ip)
	if err != nil {
		return fmt.Errorf("procurar o IP %s no netbox: %w", v.ip, err)
	}
	if len(ids) > 0 {
		return decisionErr(http.StatusConflict, "o IP %s já está no device %d do NetBox; o cadastro não cria outro (R3)", v.ip, ids[0])
	}
	if ids, err = g.named(ctx, v.label()); err != nil {
		return fmt.Errorf("procurar o nome %s no netbox: %w", v.label(), err)
	}
	if len(ids) > 0 {
		return decisionErr(http.StatusConflict, "o nome %s já é do device %d do NetBox; escolha outro nome", v.label(), ids[0])
	}
	return nil
}

// notRegistered: 409 se outro cadastro ativo já tem o IP.
func (g *registry) notRegistered(ctx context.Context, ip netip.Addr, self int64) error {
	rows, err := g.db.ListPortalDevices(ctx)
	if err != nil {
		return fmt.Errorf("listar devices do portal: %w", err)
	}
	for _, r := range rows {
		if r.ID != self && !r.RetiredAt.Valid && r.MgmtIp == ip {
			return decisionErr(http.StatusConflict, "o IP %s já está no cadastro #%d do portal", ip, r.ID)
		}
	}
	return nil
}

func uniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// Create grava o cadastro e roda o ciclo só do IP: o device nasce no
// NetBox com o que o portal declarou e o perfil, como os importados (R5).
// Em dry-run, nada é gravado: o ciclo roda com o cadastro em memória e a
// resposta diz o que seria criado (R2).
func (g *registry) Create(ctx context.Context, in portal.DeviceInput, user string) (string, error) {
	g = g.live()
	// Prazo da ação inteira, da validação à gravação; ela não é cancelada
	// se o navegador fechar no meio (o ciclo pararia no meio da gravação).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalTimeout)
	defer cancel()
	v, err := g.validate(ctx, in)
	if err != nil {
		return "", err
	}
	cp, err := g.planDeviceCreds(ctx, 0, in)
	if err != nil {
		return "", err
	}
	if err := g.notRegistered(ctx, v.ip, 0); err != nil {
		return "", err
	}
	if err := g.notInNetBox(ctx, v); err != nil {
		return "", err
	}
	if g.mode != model.Apply {
		return g.preview(ctx, v, cp, user, fmt.Sprintf("o device %s", v.label()))
	}
	row, err := g.db.CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: v.ip, Name: nonEmpty(v.name),
		Platform: nonEmpty(v.platform), Model: nonEmpty(v.model), Site: nonEmpty(v.site), Role: nonEmpty(v.role),
		Description: nonEmpty(v.description), Monitored: v.monitored, UserName: user})
	if uniqueViolation(err) {
		return "", decisionErr(http.StatusConflict, "o IP %s já está em outro cadastro do portal", v.ip)
	}
	if err != nil {
		return "", fmt.Errorf("gravar o cadastro de %s: %w", v.ip, err)
	}
	g.log.InfoContext(ctx, "device cadastrado no portal", "usuario", user, "cadastro", row.ID, "ip", v.ip.String())
	// As credenciais vão antes do ciclo: o provisionamento que ele dispara
	// já as encontra (R7).
	if err := g.saveCreds(ctx, row.ID, cp, user); err != nil {
		g.log.WarnContext(ctx, "credenciais do cadastro novo", "cadastro", row.ID, "erro", err.Error())
		return "", decisionErr(http.StatusInternalServerError, "cadastro #%d gravado, mas as credenciais não (%v); edite o cadastro para gravá-las", row.ID, err)
	}
	return g.materialize(ctx, row.ID, v, cp, user, "cadastrado")
}

// preview roda o ciclo em dry-run com o cadastro em memória.
func (g *registry) preview(ctx context.Context, v validated, cp credPlan, user, what string) (string, error) {
	r, err := g.cycle(ctx, v.ip.String(), []portalsrc.Device{v.device(user)}, g.mode)
	if errors.Is(err, errCycleBusy) {
		return "", decisionErr(http.StatusConflict, "outro ciclo de importação ou reconcile em andamento; tente de novo em instantes")
	}
	if r == nil {
		return "", fmt.Errorf("simular o cadastro de %s: %w", v.ip, err)
	}
	f := findDevice(r, v.ip)
	if !f.planned {
		return "", decisionErr(http.StatusConflict, "%s não seria criado: %s", what, f.why(r))
	}
	ch := changesFor(r.res.Plan.Changes, f.name)
	return withWarnings(fmt.Sprintf("dry-run (modes.approve_pending): o device %s seria criado com site %s, role %s e credenciais %s; nada foi gravado%s",
		f.name, orDash(ch[model.FieldSite]), orDash(ch[model.FieldRole]), credKinds(cp), monitorWarning(v.monitored)), err), nil
}

// materialize roda o ciclo em apply depois de gravar o cadastro. O próprio
// ciclo liga o cadastro ao device do IP e registra o journal
// (linkPortalDevices); aqui só se lê o resultado. Se o device ainda não
// pôde ser criado, o cadastro fica pendente e os próximos ciclos o tentam
// de novo.
func (g *registry) materialize(ctx context.Context, id int64, v validated, cp credPlan, user, verb string) (string, error) {
	pending := fmt.Sprintf("cadastro #%d %s; o device %s ainda não foi criado no NetBox", id, verb, v.label())
	r, err := g.cycle(ctx, v.ip.String(), nil, g.mode)
	if errors.Is(err, errCycleBusy) {
		return pending + ": outro ciclo em andamento, o próximo reconcile o cria", nil
	}
	if r == nil {
		return pending + ": " + err.Error(), nil
	}
	f := findDevice(r, v.ip)
	row, rerr := g.db.GetPortalDevice(ctx, id)
	if rerr != nil || row.NetboxID == nil {
		return withWarnings(pending+": "+f.why(r)+"; resolva em Pendências", err), nil
	}
	nbID := int(*row.NetboxID)
	if f.name == "" || r.applied.Created[model.RefKey(model.KindDevice, f.name)] != nbID {
		g.log.InfoContext(ctx, "cadastro do portal vinculado a device existente", "usuario", user, "cadastro", id, "netbox_id", nbID)
		return withWarnings(fmt.Sprintf("o IP %s já está no device %d do NetBox; o cadastro #%d foi vinculado a ele (R3)", v.ip, nbID, id), err), nil
	}
	g.log.InfoContext(ctx, "device do portal criado no netbox", "usuario", user, "cadastro", id, "device", f.name, "netbox_id", nbID)
	return withWarnings(fmt.Sprintf("device %s criado no NetBox (id %d) com as credenciais %s", f.name, nbID, credKinds(cp))+monitorWarning(v.monitored), err), nil
}

func int32Of(n int) (int32, error) {
	if n < 0 || n > 1<<31-1 {
		return 0, fmt.Errorf("id %d fora do intervalo", n)
	}
	return int32(n), nil // #nosec G115 -- intervalo conferido acima
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// monitorWarning lembra que o device sem monitorar não vai às ferramentas.
func monitorWarning(monitored bool) string {
	if monitored {
		return ""
	}
	return "; sem monitorar: não vai ao LibreNMS nem ao Netdisco (para levar, marque Monitorar no cadastro)"
}

// found é o device do IP no resultado do ciclo.
type found struct {
	view, name string // nome na visão e no NetBox
	planned    bool   // o plano o cria
	existing   int    // id de um device do NetBox que já tem o IP
}

func (f found) why(r *cycleResult) string {
	if f.view == "" {
		return "nenhuma fonte leu o IP neste ciclo"
	}
	if why := unresolvedFor(r.res, f.name); why != "" {
		return why
	}
	if why := unresolvedFor(r.res, f.view); why != "" {
		return why
	}
	return "veja a execução no portal"
}

// findDevice acha o device do IP na visão (gerência ou outro IP dele) e o
// nome que ele tem ou terá no NetBox.
func findDevice(r *cycleResult, ip netip.Addr) found {
	var f found
	if r.view != nil {
		for _, d := range r.view.Devices {
			if d.MgmtIP == ip {
				f.view = d.Name
				break
			}
		}
		if f.view == "" {
			for _, a := range r.view.IPs {
				if a.Address.Addr() == ip {
					f.view = a.Device
					break
				}
			}
		}
	}
	if r.nb != nil {
		for _, d := range r.nb.Devices {
			if d.MgmtIP == ip && d.IDs.NetBox > 0 {
				f.existing = d.IDs.NetBox
				break
			}
		}
		if f.existing == 0 {
			for _, a := range r.nb.IPs {
				if a.Address.Addr() == ip && a.Device != "" {
					f.existing = netboxIDOf(r.nb, a.Device)
					break
				}
			}
		}
	}
	if f.view == "" || r.res == nil {
		return f
	}
	f.name = r.res.Devices[f.view]
	if f.name == "" {
		f.name = f.view
	}
	f.planned = slices.ContainsFunc(r.res.Plan.Changes, func(c model.Change) bool {
		return c.Kind == model.KindDevice && c.Key == f.name && c.Op == model.OpCreate
	})
	return f
}

func netboxIDOf(nb *model.Intended, name string) int {
	for _, d := range nb.Devices {
		if d.Name == name {
			return d.IDs.NetBox
		}
	}
	return 0
}

// Update muda o cadastro e as credenciais. Pendente: grava e roda o ciclo
// de novo. Já criado: todo campo do portal vai na hora ao device do NetBox,
// com journal (ADR 0010, R5), e o provisionamento entra na fila.
func (g *registry) Update(ctx context.Context, id int64, in portal.DeviceInput, user string) (string, error) {
	g = g.live()
	// Prazo da ação inteira, da validação à gravação; ela não é cancelada
	// se o navegador fechar no meio (o ciclo pararia no meio da gravação).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalTimeout)
	defer cancel()
	row, err := g.row(ctx, id)
	if err != nil {
		return "", err
	}
	if row.RetiredAt.Valid {
		return "", decisionErr(http.StatusConflict, "o cadastro #%d foi retirado por %s", id, deref(row.RetiredBy))
	}
	v, err := g.validate(ctx, in)
	if err != nil {
		return "", err
	}
	cp, err := g.planDeviceCreds(ctx, id, in)
	if err != nil {
		return "", err
	}
	if v.ip != row.MgmtIp {
		if err := g.notRegistered(ctx, v.ip, id); err != nil {
			return "", err
		}
	}
	if row.NetboxID != nil {
		return g.updateCreated(ctx, row, v, cp, user)
	}
	if err := g.notInNetBox(ctx, v); err != nil {
		return "", err
	}
	if g.mode != model.Apply {
		return fmt.Sprintf("dry-run (modes.approve_pending): o cadastro #%d (%s) seria alterado e o ciclo rodaria de novo; nada foi gravado", id, v.label()), nil
	}
	if err := g.updateRow(ctx, id, v, user); err != nil {
		return "", err
	}
	if err := g.saveCreds(ctx, id, cp, user); err != nil {
		return "", err
	}
	g.log.InfoContext(ctx, "cadastro do portal alterado", "usuario", user, "cadastro", id, "ip", v.ip.String())
	return g.materialize(ctx, id, v, cp, user, "alterado")
}

// updateRow grava o formulário conferido no cadastro.
func (g *registry) updateRow(ctx context.Context, id int64, v validated, user string) error {
	_, err := g.db.UpdatePortalDevice(ctx, store.UpdatePortalDeviceParams{MgmtIp: v.ip, Name: nonEmpty(v.name),
		Platform: nonEmpty(v.platform), Model: nonEmpty(v.model), Site: nonEmpty(v.site), Role: nonEmpty(v.role),
		Description: nonEmpty(v.description), Monitored: v.monitored, UserName: user, ID: id})
	switch {
	case uniqueViolation(err):
		return decisionErr(http.StatusConflict, "o IP %s já está em outro cadastro do portal", v.ip)
	case errors.Is(err, pgx.ErrNoRows):
		return decisionErr(http.StatusConflict, "o cadastro #%d foi retirado ou excluído enquanto era alterado", id)
	case err != nil:
		return fmt.Errorf("alterar o cadastro #%d: %w", id, err)
	}
	return nil
}

// updateCreated altera o device já criado: grava o cadastro e as
// credenciais e leva os campos do portal ao device do NetBox na hora, com
// origem portal e journal (ADR 0010, R5). A troca do IP de gerência só
// chega ao primário no próximo ciclo, que tem os IPs do device.
func (g *registry) updateCreated(ctx context.Context, row store.PortalDevice, v validated, cp credPlan, user string) (string, error) {
	nbID := int(*row.NetboxID)
	if g.lock != nil && g.mode == model.Apply {
		release, err := g.lock(ctx)
		if errors.Is(err, errCycleBusy) {
			return "", decisionErr(http.StatusConflict, "outro ciclo de importação ou reconcile em andamento; tente de novo em instantes")
		}
		if err != nil {
			return "", err
		}
		defer release()
		// Com a trava, o cadastro é o que ficou depois do ciclo.
		if row, err = g.row(ctx, row.ID); err != nil {
			return "", err
		}
		if row.NetboxID == nil || int(*row.NetboxID) != nbID {
			return "", decisionErr(http.StatusConflict, "o cadastro #%d mudou de device no NetBox enquanto era alterado; abra-o de novo", row.ID)
		}
	}
	dev, err := g.device(ctx, nbID)
	if err != nil {
		return "", fmt.Errorf("ler o device %d do netbox: %w", nbID, err)
	}
	if dev == nil {
		return "", decisionErr(http.StatusConflict, "o device %d não está mais no NetBox; o próximo ciclo o recria pelo cadastro #%d", nbID, row.ID)
	}
	if err := g.notOtherDevice(ctx, v, row, nbID); err != nil {
		return "", err
	}
	cat, err := g.catalog(ctx)
	if err != nil {
		return "", fmt.Errorf("cadastro base do netbox: %w", err)
	}
	// O cadastro alterado decide o que muda no device, como no ciclo.
	next := row
	next.MgmtIp, next.Name, next.Platform, next.Model = v.ip, nonEmpty(v.name), nonEmpty(v.platform), nonEmpty(v.model)
	next.Site, next.Role, next.Description, next.Monitored = nonEmpty(v.site), nonEmpty(v.role), nonEmpty(v.description), v.monitored
	cur := *dev
	cur.IDs.NetBox = nbID
	res := &importer.Result{}
	_, unresolved := enforceRegistry([]store.PortalDevice{next}, &model.Intended{Devices: []model.Device{cur}, Catalog: cat}, res)
	var later []string
	for _, u := range unresolved {
		if u.Kind == pendingOwnedRef {
			return "", decisionErr(http.StatusConflict, "%s", u.Detail)
		}
		later = append(later, "IP de gerência")
	}
	plan := res.Plan
	fields := make([]string, 0, len(plan.Changes))
	for i := range plan.Changes {
		plan.Changes[i].Reason = "alterado por " + user + " no portal"
		fields = append(fields, plan.Changes[i].Field)
	}
	what := slices.Concat(fields, later)
	if !cp.empty() {
		what = append(what, "credenciais ("+credKinds(cp)+")")
	}
	if len(what) == 0 && sameRow(row, next) {
		return fmt.Sprintf("nada mudou no device %s", dev.Name), nil
	}
	if g.mode != model.Apply {
		return fmt.Sprintf("dry-run (modes.approve_pending): o device %s teria %s alterados; nada foi gravado", dev.Name, orDash(strings.Join(what, ", "))), nil
	}
	if err := g.updateRow(ctx, row.ID, v, user); err != nil {
		return "", err
	}
	if err := g.saveCreds(ctx, row.ID, cp, user); err != nil {
		return "", err
	}
	out := fmt.Sprintf("cadastro #%d alterado", row.ID)
	if len(plan.Changes) > 0 {
		if _, err := g.apply(ctx, plan, g.mode); err != nil {
			g.log.WarnContext(ctx, "alterar o device do portal no netbox", "device", dev.Name, "erro", err.Error())
			return withWarnings(fmt.Sprintf("cadastro #%d alterado, mas o NetBox recusou a mudança no device %s; o próximo ciclo tenta de novo", row.ID, dev.Name), err), nil
		}
		out = fmt.Sprintf("device %s alterado no NetBox: %s", dev.Name, strings.Join(fields, ", "))
		msg := fmt.Sprintf("Alterado por %s no Palantir (cadastro #%d do portal): %s.", user, row.ID, strings.Join(fields, ", "))
		if jerr := g.journal(ctx, nbID, msg, g.mode); jerr != nil {
			g.log.WarnContext(ctx, "journal da alteração no netbox", "device", dev.Name, "erro", jerr.Error())
			out += "; o registro no journal falhou (veja o log)"
		}
	}
	if !cp.empty() {
		out += "; credenciais gravadas (" + credKinds(cp) + ")"
	}
	if len(later) > 0 {
		out += fmt.Sprintf("; o IP de gerência %s vira o primário no próximo ciclo, quando o device tiver esse IP no NetBox", v.ip)
	}
	if g.enqueue != nil && v.monitored {
		if _, err := g.enqueue(ctx, nbID); err != nil {
			g.log.WarnContext(ctx, "pôr o provisionamento na fila", "device", dev.Name, "erro", err.Error())
			out += "; o provisionamento fica para o próximo reconcile"
		} else {
			out += "; LibreNMS e Netdisco atualizados em instantes"
		}
	}
	g.log.InfoContext(ctx, "device do portal alterado", "usuario", user, "cadastro", row.ID, "device", dev.Name, "campos", strings.Join(what, ","))
	return out + monitorWarning(v.monitored), nil
}

// notOtherDevice: 409 se o IP ou o nome novos já são de outro device do
// NetBox (R3).
func (g *registry) notOtherDevice(ctx context.Context, v validated, row store.PortalDevice, self int) error {
	other := func(ids []int) int {
		for _, id := range ids {
			if id != self {
				return id
			}
		}
		return 0
	}
	if v.ip != row.MgmtIp {
		ids, err := g.existing(ctx, v.ip)
		if err != nil {
			return fmt.Errorf("procurar o IP %s no netbox: %w", v.ip, err)
		}
		if id := other(ids); id != 0 {
			return decisionErr(http.StatusConflict, "o IP %s já está no device %d do NetBox", v.ip, id)
		}
	}
	if v.name != "" && v.name != str(row.Name) {
		ids, err := g.named(ctx, v.name)
		if err != nil {
			return fmt.Errorf("procurar o nome %s no netbox: %w", v.name, err)
		}
		if id := other(ids); id != 0 {
			return decisionErr(http.StatusConflict, "o nome %s já é do device %d do NetBox; escolha outro nome", v.name, id)
		}
	}
	return nil
}

// sameRow: o formulário não muda nenhum campo do cadastro.
func sameRow(a, b store.PortalDevice) bool {
	return a.MgmtIp == b.MgmtIp && str(a.Name) == str(b.Name) && str(a.Platform) == str(b.Platform) && str(a.Model) == str(b.Model) &&
		str(a.Site) == str(b.Site) && str(a.Role) == str(b.Role) && str(a.Description) == str(b.Description) && a.Monitored == b.Monitored
}

// credKinds lista os tipos de credencial que o plano grava.
func credKinds(cp credPlan) string {
	k := cp.kinds()
	if len(k) == 0 {
		return "nenhuma"
	}
	return strings.Join(k, ", ")
}

// Retire encerra o cadastro. Device já criado passa a decommissioning no
// NetBox (nunca é apagado, R4) e assim fica, mesmo se continuar observado.
func (g *registry) Retire(ctx context.Context, id int64, user string) (string, error) {
	g = g.live()
	// Prazo da ação inteira, da validação à gravação; ela não é cancelada
	// se o navegador fechar no meio (o ciclo pararia no meio da gravação).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalTimeout)
	defer cancel()
	row, err := g.row(ctx, id)
	if err != nil {
		return "", err
	}
	if row.RetiredAt.Valid {
		return "", decisionErr(http.StatusConflict, "o cadastro #%d já foi retirado por %s", id, deref(row.RetiredBy))
	}
	label := deviceRow(row).Name
	if label == "" {
		label = portalsrc.DefaultName(row.MgmtIp)
	}
	var (
		plan model.Plan
		dev  *model.Device
		nbID int
	)
	if row.NetboxID != nil {
		nbID = int(*row.NetboxID)
		if dev, err = g.device(ctx, nbID); err != nil {
			return "", fmt.Errorf("ler o device %d do netbox: %w", nbID, err)
		}
	}
	if dev != nil && dev.Status != deviceDecommissioning {
		label = dev.Name
		plan.Changes = []model.Change{{Kind: model.KindDevice, Op: model.OpUpdate, Key: dev.Name, ObjectID: nbID,
			Field: model.FieldStatus, From: dev.Status, To: deviceDecommissioning, Origin: model.OriginPortal,
			Reason: "retirado por " + user + " no portal"}}
	}
	if g.mode != model.Apply {
		if len(plan.Changes) > 0 {
			return fmt.Sprintf("dry-run (modes.approve_pending): o device %s passaria a decommissioning e o cadastro #%d seria encerrado; nada foi gravado", label, id), nil
		}
		return fmt.Sprintf("dry-run (modes.approve_pending): o cadastro #%d (%s) seria encerrado; nada foi gravado", id, label), nil
	}
	out := fmt.Sprintf("cadastro #%d (%s) encerrado", id, label)
	if len(plan.Changes) > 0 {
		if _, err := g.apply(ctx, plan, g.mode); err != nil {
			return "", fmt.Errorf("passar %s a decommissioning no netbox: %w", label, err)
		}
		out = fmt.Sprintf("device %s passou a decommissioning no NetBox e o cadastro #%d foi encerrado", label, id)
		if jerr := g.journal(ctx, nbID, fmt.Sprintf("Retirado por %s no Palantir (cadastro #%d do portal).", user, id), g.mode); jerr != nil {
			g.log.WarnContext(ctx, "journal da retirada no netbox", "device", label, "erro", jerr.Error())
			out += "; o registro no journal falhou (veja o log)"
		}
	}
	if _, err := g.db.RetirePortalDevice(ctx, store.RetirePortalDeviceParams{UserName: &user, ID: id}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", decisionErr(http.StatusConflict, "o cadastro #%d já foi retirado", id)
		}
		return "", fmt.Errorf("encerrar o cadastro #%d: %w", id, err)
	}
	g.log.InfoContext(ctx, "cadastro do portal retirado", "usuario", user, "cadastro", id, "device", label)
	return out, nil
}

// Delete exclui o device pelo portal, em cascata com o LibreNMS, o
// Netdisco e o NetBox (R4, ADR 0010). confirm é o nome do device digitado
// pelo operador.
func (g *registry) Delete(ctx context.Context, id int64, confirm, user string) (string, error) {
	if g.cascade == nil {
		return "", decisionErr(http.StatusServiceUnavailable, "exclusão indisponível: o serviço subiu sem o provisionamento")
	}
	// A cascata não é cancelada se o navegador fechar no meio.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalTimeout)
	defer cancel()
	row, err := g.row(ctx, id)
	if err != nil {
		return "", err
	}
	return g.cascade.Delete(ctx, row, deviceLabel(row), confirm, user)
}

// newRegistry monta o cadastro de devices do serve.
func newRegistry(cfg *config.Config, db registryStore, nb *netbox.Store,
	run func(ctx context.Context, ip string, extra []portalsrc.Device, mode model.Mode) (*cycleResult, error), log *slog.Logger) *registry {
	return &registry{
		db: db, mode: cfg.Modes.ApprovePending, log: log.With("component", "cadastro-portal"),
		catalog:  nb.Catalog,
		existing: nb.DevicesWithIP,
		named:    nb.DevicesNamed,
		device:   nb.Device,
		cycle:    run,
		apply:    nb.Apply,
		journal: func(ctx context.Context, id int, msg string, mode model.Mode) error {
			return nb.Journal(ctx, id, netbox.JournalInfo, msg, mode)
		},
	}
}
