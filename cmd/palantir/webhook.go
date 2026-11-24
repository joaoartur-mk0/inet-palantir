package main

import (
	"context"
	"log/slog"
	"net/netip"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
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
	row := store.InsertWebhookEventParams{
		RequestID: ev.RequestID,
		Model:     ev.Model,
		Event:     ev.Event,
		ObjectID:  int32(ev.ObjectID), //nolint:gosec // parseWebhook limita a math.MaxInt32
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

// provisioning liga o provisionamento (0.4) aos jobs do serve, com
// modes.provision (R2).
func provisioning(cfg *config.Config, pool *pgxpool.Pool, c *sourceClients, log *slog.Logger) *jobs.Provisioning {
	svc := &provision.Service{
		NetBox:   c.netbox,
		Monitor:  provision.LibreNMSRegistry{C: c.librenms},
		Topology: provision.NetdiscoRegistry{C: c.netdisco},
		Rec:      provision.StoreRecorder{Q: store.New(pool)},
		Profiles: cfg.Secrets.CredentialProfiles,
		Mode:     cfg.Modes.Provision,
		Grace:    cfg.Provision.RemovalGrace,
		Log:      log.With("component", "provision"),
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
	return &jobs.Provisioning{
		Service: svc, RemovalGrace: cfg.Provision.RemovalGrace, Debounce: jobs.DefaultDebounce,
		PostCheck: pc, PostCheckDelay: jobs.DefaultPostCheckDelay,
		Concurrency: cfg.Provision.Concurrency, JobTimeout: cfg.Provision.JobTimeout,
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
