package main

import (
	"context"
	"log/slog"
	"net/netip"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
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
		job = &jobs.NetboxEventArgs{RequestID: ev.RequestID, Model: ev.Model, Event: ev.Event, ObjectID: ev.ObjectID}
		if d := ev.Deleted; d != nil {
			job.Deleted = &jobs.DeletedDevice{Name: d.Name, PrimaryIP: d.PrimaryIP, LibreNMSID: d.LibreNMSID}
		}
	}
	return s.jc.RecordWebhook(ctx, row, job)
}
