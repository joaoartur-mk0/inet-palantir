package main

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
)

func TestObjectID32(t *testing.T) {
	id, err := objectID32(42)
	require.NoError(t, err)
	assert.Equal(t, int32(42), id)
	id, err = objectID32(math.MaxInt32)
	require.NoError(t, err)
	assert.Equal(t, int32(math.MaxInt32), id)
	for _, bad := range []int{0, -1, math.MaxInt32 + 1} {
		_, err := objectID32(bad)
		assert.Error(t, err, "id %d", bad)
	}
}

func TestWebhookSinkRecusaObjectIDForaDoIntervalo(t *testing.T) {
	// Sem cliente de jobs: o erro tem de vir antes de qualquer gravação.
	dup, err := webhookSink{}.Record(t.Context(), api.WebhookEvent{RequestID: "r", Model: "dcim.device", Event: "updated", ObjectID: math.MaxInt32 + 1})
	require.Error(t, err)
	assert.False(t, dup)
}
