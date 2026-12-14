package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
)

func TestProvisionRetryEnfileiraAsVencidas(t *testing.T) {
	fp := &fakeProvisioner{}
	ctx, c := clienteComProvisionamento(t, &Provisioning{Service: fp, Retry: true, RetryEvery: time.Hour,
		RetryKinds: []string{provision.PendingFailed}})
	_, err := c.pool.Exec(ctx, `INSERT INTO device_inventory (netbox_id, name, state, next_attempt_at) VALUES
		(42, 'D42', 'aguardando', now() - interval '1 minute'),
		(43, 'D43', 'falhou', now() + interval '1 hour'),
		(44, 'D44', 'falhou', now() - interval '1 minute')`)
	require.NoError(t, err)
	_, err = c.pool.Exec(ctx, `INSERT INTO pending_items (kind, object_key, source, status) VALUES
		('provision_failed', 'netbox-device:44', 'provision', 'exception')`)
	require.NoError(t, err)

	require.NoError(t, c.Start(ctx)) // RunOnStart: a primeira rodada sai na subida
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	require.Eventually(t, func() bool { return len(fp.calls()) == 1 }, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, []int{42}, fp.calls(), "só a vencida; a agendada espera e a exceção fica de fora")
	var next *time.Time
	require.NoError(t, c.pool.QueryRow(ctx, `SELECT next_attempt_at FROM device_inventory WHERE netbox_id = 42`).Scan(&next))
	assert.Nil(t, next, "tirada da agenda; o provision_device agenda a seguinte")
}
