package jobs

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/store/storetest"
)

func novoCliente(t *testing.T) (context.Context, *pgxpool.Pool, *Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := store.Connect(ctx, storetest.NewDB(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = store.Migrate(ctx, pool)
	require.NoError(t, err)
	c, err := NewClient(pool, config.Defaults().Concurrency, slog.New(slog.DiscardHandler), nil, nil, nil)
	require.NoError(t, err)
	return ctx, pool, c
}

func contar(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(ctx, sql).Scan(&n))
	return n
}

func TestRecordWebhookGravaEEnfileiraNaMesmaTransacao(t *testing.T) {
	ctx, pool, c := novoCliente(t)
	ev := store.InsertWebhookEventParams{RequestID: "r1", Model: "dcim.device", Event: "updated", ObjectID: 42, Username: "noc"}
	job := &NetboxEventArgs{RequestID: "r1", Model: "dcim.device", Event: "updated", ObjectID: 42}

	dup, err := c.RecordWebhook(ctx, ev, job)
	require.NoError(t, err)
	assert.False(t, dup)
	assert.Equal(t, 1, contar(ctx, t, pool, `SELECT count(*) FROM river_job WHERE kind = 'netbox_event'`))

	// Reenvio do NetBox: nada novo (R3).
	dup, err = c.RecordWebhook(ctx, ev, job)
	require.NoError(t, err)
	assert.True(t, dup)
	assert.Equal(t, 1, contar(ctx, t, pool, `SELECT count(*) FROM webhook_events`))
	assert.Equal(t, 1, contar(ctx, t, pool, `SELECT count(*) FROM river_job`))

	// Mesma requisição, outro objeto (edição em lote): processado (00003).
	ev2, job2 := ev, *job
	ev2.ObjectID, job2.ObjectID = 43, 43
	dup, err = c.RecordWebhook(ctx, ev2, &job2)
	require.NoError(t, err)
	assert.False(t, dup)
	assert.Equal(t, 2, contar(ctx, t, pool, `SELECT count(*) FROM river_job`))
}

func TestR6_WebhookIgnoradoNaoEnfileira(t *testing.T) {
	ctx, pool, c := novoCliente(t)
	ev := store.InsertWebhookEventParams{RequestID: "r2", Model: "dcim.device", Event: "updated", ObjectID: 42, Username: "palantir", Ignored: true}
	dup, err := c.RecordWebhook(ctx, ev, nil)
	require.NoError(t, err)
	assert.False(t, dup)
	assert.Equal(t, 1, contar(ctx, t, pool, `SELECT count(*) FROM webhook_events WHERE ignored`))
	assert.Equal(t, 0, contar(ctx, t, pool, `SELECT count(*) FROM river_job`))
}
