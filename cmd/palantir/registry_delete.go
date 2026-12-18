package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// cascadeStore é o banco da exclusão pelo portal.
type cascadeStore interface {
	DeletePortalDevice(ctx context.Context, arg store.DeletePortalDeviceParams) (store.PortalDevice, error)
	ListDeletingPortalDevices(ctx context.Context) ([]store.PortalDevice, error)
	FinishPortalDeviceDelete(ctx context.Context, id int64) error
}

// cascader é a exclusão de um device do cadastro em cascata: LibreNMS e
// Netdisco na hora (sem carência) e depois o NetBox (R4, R8, ADR 0010).
// Só a exclusão pelo portal chega aqui. O cadastro é marcado excluído
// antes da cascata: o que falhar fica para o próximo ciclo, que tenta de
// novo (Retry), e enquanto isso o device não é provisionado de novo nem
// adotado.
type cascader struct {
	db cascadeStore
	// removeCreds apaga as credenciais do device (nil: sem chave mestra).
	removeCreds func(ctx context.Context, id int64, user string) error
	// device lê o device do NetBox (nil se não existe).
	device func(ctx context.Context, id int) (*model.Device, error)
	// purge tira o device do LibreNMS e do Netdisco no modo dado: o mesmo
	// da exclusão do NetBox, lido uma vez só (R2).
	purge func(ctx context.Context, netboxID int, del *provision.Deleted, mode model.Mode) error
	// deleteNetBox apaga o device do NetBox.
	deleteNetBox func(ctx context.Context, id int, mode model.Mode) error
	// modes são o modo do portal (modes.approve_pending) e o do
	// provisionamento: a cascata só grava com os dois em apply.
	modes func(ctx context.Context) (portal, provision model.Mode)
	log   *slog.Logger
}

// mode é o modo efetivo da cascata e, em dry-run, qual modo a segura.
func (c *cascader) mode(ctx context.Context) (model.Mode, string) {
	p, prov := c.modes(ctx)
	switch {
	case p != model.Apply:
		return model.DryRun, "modes.approve_pending"
	case prov != model.Apply:
		return model.DryRun, "modes.provision"
	}
	return model.Apply, ""
}

// errCascade é a cascata que não terminou: o cadastro já está excluído e o
// ciclo tenta de novo.
var errCascade = errors.New("cascata incompleta")

// run tira das ferramentas e depois do NetBox o device do cadastro
// excluído, as três no mesmo modo. Só em apply: a cascata em dry-run não
// chega aqui.
func (c *cascader) run(ctx context.Context, row store.PortalDevice, mode model.Mode) error {
	if row.NetboxID == nil {
		return nil // nunca chegou ao NetBox: nada a apagar
	}
	id := int(*row.NetboxID)
	d, err := c.device(ctx, id)
	if err != nil {
		return fmt.Errorf("%w: ler o device %d do netbox: %w", errCascade, id, err)
	}
	del := &provision.Deleted{Name: str(row.Name), PrimaryIP: row.MgmtIp}
	if d != nil {
		del.Name = d.Name
		if d.MgmtIP.IsValid() {
			del.PrimaryIP = d.MgmtIP
		}
		del.NetdiscoIP, del.LibreNMSID = d.IDs.NetdiscoIP, d.IDs.LibreNMS
	}
	// Primeiro as ferramentas: com o device ainda no NetBox, a identidade
	// (librenms_id, IP do Netdisco) é a dele.
	if err := c.purge(ctx, id, del, mode); err != nil {
		return fmt.Errorf("%w: tirar %s do librenms e do netdisco: %w", errCascade, cmp.Or(del.Name, row.MgmtIp.String()), err)
	}
	if d != nil {
		if err := c.deleteNetBox(ctx, id, mode); err != nil {
			return fmt.Errorf("%w: apagar %s do netbox: %w", errCascade, d.Name, err)
		}
	}
	if err := c.db.FinishPortalDeviceDelete(ctx, row.ID); err != nil {
		return fmt.Errorf("concluir a exclusão do cadastro %d: %w", row.ID, err)
	}
	c.log.InfoContext(ctx, "device excluído em cascata (netbox, librenms e netdisco)", "cadastro", row.ID, "device", del.Name, "netbox_id", id)
	return nil
}

// Delete exclui o cadastro id pelo portal. confirm é o nome do device (ou
// o IP, sem nome) digitado pelo operador.
func (c *cascader) Delete(ctx context.Context, row store.PortalDevice, label, confirm, user string) (string, error) {
	if strings.TrimSpace(confirm) != label {
		return "", decisionErr(http.StatusBadRequest, "para excluir, digite o nome do device exatamente como aparece: %s", label)
	}
	mode, held := c.mode(ctx)
	if mode != model.Apply {
		what := "apagado do cadastro do Palantir"
		if row.NetboxID != nil {
			what = "tirado do LibreNMS e do Netdisco, apagado do NetBox e do cadastro do Palantir"
		}
		return fmt.Sprintf("dry-run (%s): o device %s seria %s, com as credenciais; nada foi gravado", held, label, what), nil
	}
	deleted, err := c.db.DeletePortalDevice(ctx, store.DeletePortalDeviceParams{UserName: user, ID: row.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", decisionErr(http.StatusConflict, "o cadastro #%d já foi excluído", row.ID)
	}
	if err != nil {
		return "", fmt.Errorf("excluir o cadastro #%d: %w", row.ID, err)
	}
	c.log.InfoContext(ctx, "cadastro excluído pelo portal", "usuario", user, "cadastro", row.ID, "device", label)
	out := fmt.Sprintf("device %s excluído", label)
	if c.removeCreds != nil {
		if err := c.removeCreds(ctx, row.ID, user); err != nil {
			c.log.WarnContext(ctx, "apagar as credenciais do device excluído", "cadastro", row.ID, "erro", err.Error())
			out += "; as credenciais não foram apagadas (veja o log)"
		}
	}
	if err := c.run(ctx, deleted, mode); err != nil {
		if !errors.Is(err, errCascade) {
			return "", err
		}
		c.log.WarnContext(ctx, "exclusão em cascata incompleta; o ciclo tenta de novo", "cadastro", row.ID, "erro", err.Error())
		return out + " do cadastro; a saída das outras ferramentas falhou e o próximo ciclo tenta de novo (veja a pendência)", nil
	}
	if row.NetboxID == nil {
		return out + " do cadastro (ainda não estava no NetBox)", nil
	}
	return out + " do cadastro, do NetBox, do LibreNMS e do Netdisco", nil
}

// Retry retoma as cascatas que não terminaram, no ciclo (R3: rodar de novo
// só termina o que falta).
func (c *cascader) Retry(ctx context.Context) {
	mode, _ := c.mode(ctx)
	if mode != model.Apply {
		return
	}
	rows, err := c.db.ListDeletingPortalDevices(ctx)
	if err != nil {
		c.log.WarnContext(ctx, "ler as exclusões em curso", "erro", err.Error())
		return
	}
	for _, r := range rows {
		if err := c.run(ctx, r, mode); err != nil {
			c.log.WarnContext(ctx, "exclusão em cascata ainda incompleta", "cadastro", r.ID, "erro", err.Error())
		}
	}
}

// deviceLabel é o nome que o operador digita para confirmar a exclusão.
func deviceLabel(row store.PortalDevice) string {
	if n := str(row.Name); n != "" {
		return n
	}
	return portalsrc.DefaultName(row.MgmtIp)
}

// newCascader liga a exclusão em cascata do serve: o NetBox do serviço, o
// provisionamento com o modo vigente e as credenciais (nil sem chave).
func newCascader(pool *pgxpool.Pool, c *sourceClients, prov liveProvisioner, live *liveConfig, creds *confstore.DeviceCredentials, log *slog.Logger) *cascader {
	cs := &cascader{
		db:     store.New(pool),
		device: c.netbox.Device,
		purge: func(ctx context.Context, netboxID int, del *provision.Deleted, mode model.Mode) error {
			s := prov.svc(ctx)
			s.Mode = mode
			return s.Purge(ctx, netboxID, del)
		},
		deleteNetBox: c.netbox.DeleteDevice,
		modes: func(ctx context.Context) (model.Mode, model.Mode) {
			cfg := live.Refresh(ctx)
			return cfg.Modes.ApprovePending, cfg.Modes.Provision
		},
		log: log.With("component", "exclusao"),
	}
	if creds != nil {
		cs.removeCreds = creds.RemoveAll
	}
	return cs
}
