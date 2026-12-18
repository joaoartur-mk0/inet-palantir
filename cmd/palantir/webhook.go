package main

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/netip"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/notify"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// webhookConfig monta o webhook do NetBox do serve (M3.1). As origens já
// foram validadas por config.Load.
func webhookConfig(cfg *config.Config, jc *jobs.Client, log *slog.Logger) api.WebhookConfig {
	var sources []netip.Prefix
	for _, s := range cfg.NetBox.WebhookSources {
		if p, ok := config.ParseSubnet(s); ok {
			sources = append(sources, p)
		}
	}
	return api.WebhookConfig{
		Secret:          cfg.Secrets.NetBoxWebhookSecret,
		Sources:         sources,
		ServiceUsername: cfg.NetBox.ServiceUsername,
		Sink:            webhookSink{jc},
		Log:             log,
	}
}

// webhookSink grava o webhook e enfileira netbox_event, exceto quando o
// autor é o Palantir (R6).
type webhookSink struct{ jc *jobs.Client }

func (s webhookSink) Record(ctx context.Context, ev api.WebhookEvent) (bool, error) {
	objectID, err := objectID32(ev.ObjectID)
	if err != nil {
		return false, err
	}
	row := store.InsertWebhookEventParams{
		RequestID: ev.RequestID,
		Model:     ev.Model,
		Event:     ev.Event,
		ObjectID:  objectID,
		Username:  ev.Username,
		Ignored:   ev.Ignored,
	}
	var job *jobs.NetboxEventArgs
	if !ev.Ignored {
		job = &jobs.NetboxEventArgs{RequestID: ev.RequestID, Model: ev.Model, Event: ev.Event, ObjectID: ev.ObjectID, DeviceID: ev.DeviceID}
		if d := ev.Deleted; d != nil {
			job.Deleted = &jobs.DeletedDevice{Name: d.Name, PrimaryIP: d.PrimaryIP, NetdiscoIP: d.NetdiscoIP, LibreNMSID: d.LibreNMSID}
		}
	}
	return s.jc.RecordWebhook(ctx, row, job)
}

// objectID32 converte o id do objeto para a coluna int de webhook_events.
// O parseWebhook já recusa ids fora do intervalo; a conferência aqui não
// depende disso.
func objectID32(id int) (int32, error) {
	if id < 1 || id > math.MaxInt32 {
		return 0, fmt.Errorf("webhook: object_id %d fora do intervalo", id)
	}
	return int32(id), nil
}

// provisioning liga o provisionamento (0.4) aos jobs do serve, com
// modes.provision (R2).
func provisioning(live *liveConfig, pool *pgxpool.Pool, c *sourceClients, creds *confstore.DeviceCredentials, log *slog.Logger) *jobs.Provisioning {
	cfg := live.Current()
	var cs provision.CredentialSource
	if creds != nil {
		cs = &credSource{creds: creds, log: log.With("component", "credenciais"),
			profiles: func() map[string]config.CredentialProfile { return live.Current().Secrets.CredentialProfiles }}
	}
	svc := &provision.Service{
		NetBox:      c.netbox,
		Monitor:     provision.LibreNMSRegistry{C: c.librenms},
		Topology:    provision.NetdiscoRegistry{C: c.netdisco},
		Rec:         provision.StoreRecorder{Q: store.New(pool)},
		Inventory:   provision.StoreRecorder{Q: store.New(pool)},
		Credentials: cs,
		Registry:    registryGuard{q: store.New(pool)},
		DeviceAuth:  deviceAuthGate(pool, creds),
		Mode:        cfg.Modes.Provision,
		Grace:       cfg.Provision.RemovalGrace,
		Log:         log.With("component", "provision"),
	}
	pc := &provision.PostCheck{
		NetBox:    c.netbox,
		Monitor:   svc.Monitor,
		Inspector: inspector{cfg: cfg, clients: c, log: log.With("component", "post_provision_check")},
		Journal:   c.netbox,
		Notifier:  notify.New(cfg.Telegram, cfg.Secrets.TelegramBotToken, log.With("component", "notify")),
		Mode:      cfg.Modes.Provision,
		Log:       log.With("component", "post_provision_check"),
	}
	svc.OnInventory = func(ctx context.Context, inv provision.Inventory, ch provision.InventoryChange) {
		msg, ok := provision.InventoryMessage(inv, ch)
		if !ok {
			return
		}
		// Banco do Palantir e aviso: o modo vale como no post_provision_check.
		if err := pc.Notifier.Send(ctx, notify.Message{Text: msg}, live.Current().Modes.Provision); err != nil {
			log.WarnContext(ctx, "aviso de troca de estado do provisionamento não enviado", "device", inv.Name, "erro", err.Error())
		}
	}
	// O modo, a carência e a espera das tentativas são relidos a cada job
	// (configuração no banco, M4.10); a concorrência e o prazo da fila só
	// mudam ao reiniciar.
	return &jobs.Provisioning{
		Service: liveProvisioner{live: live, base: svc}, RemovalGrace: cfg.Provision.RemovalGrace, Debounce: jobs.DefaultDebounce,
		PostCheck: livePostCheck{live: live, base: pc}, PostCheckDelay: jobs.DefaultPostCheckDelay,
		Concurrency: cfg.Provision.Concurrency, JobTimeout: cfg.Provision.JobTimeout,
		Retry: true, RetryEvery: jobs.DefaultRetryEvery, RetryKinds: provisionPendingKinds,
		DeviceAuth: deviceAuthJob(live, pool, creds, log),
	}
}

// trustedProxies devolve os proxies de trusted_proxies na forma que
// config.Validate conferiu (sem espaços, IPv4 mapeado em IPv6 como IPv4).
func trustedProxies(cfg *config.Config) []string {
	out := make([]string, 0, len(cfg.TrustedProxies))
	for _, s := range cfg.TrustedProxies {
		if p, ok := config.ParseSubnet(s); ok {
			out = append(out, p.String())
		}
	}
	return out
}
