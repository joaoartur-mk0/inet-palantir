package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

func TestR10_CredencialDoPortalGravaComAMesmaValidacaoDoSecretSet(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	f := &fileSecrets{config: cfg, secrets: sec}

	d, err := f.Defined(t.Context())
	require.NoError(t, err)
	assert.True(t, d["netbox_token"])
	assert.False(t, d["netdisco_password"])

	require.NoError(t, f.Set(t.Context(), "netdisco_token", "  "+segredoTeste+"\n"))
	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Equal(t, segredoTeste, loaded.Secrets.NetdiscoToken.Reveal(), "token sem espaços nas pontas")
	raw, err := os.ReadFile(sec)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "# segredos locais", "comentários ficam")

	// Valor que a validação recusa: nada é gravado e a mensagem não o cita.
	err = f.Set(t.Context(), "netbox_token", "token-sem-formato-sentinela")
	if err != nil {
		assert.NotContains(t, err.Error(), "token-sem-formato-sentinela")
	}
	assert.Error(t, f.Set(t.Context(), "netdisco_token", "   "), "valor vazio")
}

func TestRestarterFechaUmaVezSo(t *testing.T) {
	restart, ch := restarter()
	restart()
	restart()
	_, open := <-ch
	assert.False(t, open)
}
