package jobs

import (
	"context"
	"fmt"

	"github.com/riverqueue/river"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// NetboxEventArgs é o job netbox_event: um webhook aceito do NetBox, que o
// worker traduz em provisionamento (tabela 3.3). A deduplicação é feita por
// webhook_events na mesma transação da inserção, não pelo River.
type NetboxEventArgs struct {
	RequestID string `json:"request_id"`
	Model     string `json:"model"`
	Event     string `json:"event"`
	ObjectID  int    `json:"object_id"`
	// Deleted é o último estado do device excluído (só em deleted).
	Deleted *DeletedDevice `json:"deleted,omitempty"`
	// DeviceID é o device de um evento de IP (ipam.ipaddress).
	DeviceID int `json:"device_id,omitempty"`
}

// DeletedDevice é o que o webhook trouxe de um device excluído do NetBox.
type DeletedDevice = provision.Deleted

// Kind é o nome do job no River.
func (NetboxEventArgs) Kind() string { return "netbox_event" }

// InsertOpts põe o job na fila default com até 5 tentativas (seção 6.1).
func (NetboxEventArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: maxAttempts}
}

// maxAttempts é o limite de tentativas dos jobs (seção 6.1).
const maxAttempts = 5

// RecordWebhook grava o webhook em webhook_events e, se job não for nil,
// enfileira netbox_event na mesma transação: o evento nunca fica gravado sem
// job nem o job sem o registro. dup informa que o mesmo evento já tinha sido
// recebido; nada é gravado nem enfileirado de novo (R3).
func (c *Client) RecordWebhook(ctx context.Context, ev store.InsertWebhookEventParams, job *NetboxEventArgs) (dup bool, err error) {
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("abrir transação do webhook: %w", err)
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()

	n, err := store.New(tx).InsertWebhookEvent(ctx, ev)
	if err != nil {
		return false, fmt.Errorf("gravar webhook_events: %w", err)
	}
	if n == 0 {
		return true, nil
	}
	if job != nil {
		if _, err := c.River.InsertTx(ctx, tx, *job, nil); err != nil {
			return false, fmt.Errorf("enfileirar netbox_event: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("gravar webhook: %w", err)
	}
	return false, nil
}
