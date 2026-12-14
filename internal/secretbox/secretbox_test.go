package secretbox

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sentinela = "s3gr3d0-que-nao-pode-vazar"

func novaChave(t *testing.T) (*Key, string) {
	t.Helper()
	h, err := Generate()
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "master.key")
	require.NoError(t, WriteFile(p, h))
	k, err := LoadFile(p)
	require.NoError(t, err)
	return k, p
}

func TestR10_SelaEAbre(t *testing.T) {
	k, _ := novaChave(t)
	nonce, ct, err := k.Seal("netbox_token", []byte(sentinela))
	require.NoError(t, err)
	assert.False(t, bytes.Contains(ct, []byte(sentinela)), "texto cifrado não contém o valor")
	out, err := k.Open("netbox_token", nonce, ct)
	require.NoError(t, err)
	assert.Equal(t, sentinela, string(out))

	n2, ct2, err := k.Seal("netbox_token", []byte(sentinela))
	require.NoError(t, err)
	assert.NotEqual(t, nonce, n2, "nonce novo a cada gravação")
	assert.NotEqual(t, ct, ct2)
}

func TestR10_ValorTrocadoEntreLinhasFalha(t *testing.T) {
	k, _ := novaChave(t)
	nonce, ct, err := k.Seal("librenms_token", []byte(sentinela))
	require.NoError(t, err)
	_, err = k.Open("netbox_token", nonce, ct)
	require.ErrorIs(t, err, ErrOpen, "o nome do segredo é autenticado")

	ct[0] ^= 1
	_, err = k.Open("librenms_token", nonce, ct)
	require.ErrorIs(t, err, ErrOpen, "valor adulterado")
	_, err = k.Open("librenms_token", nonce[:4], ct)
	require.ErrorIs(t, err, ErrOpen)
}

func TestR10_ChaveErradaFalha(t *testing.T) {
	k1, _ := novaChave(t)
	k2, _ := novaChave(t)
	assert.NotEqual(t, k1.ID(), k2.ID())
	nonce, ct, err := k1.Seal("x", []byte(sentinela))
	require.NoError(t, err)
	_, err = k2.Open("x", nonce, ct)
	require.ErrorIs(t, err, ErrOpen)
	assert.NotContains(t, err.Error(), sentinela)
}

func TestR10_ArquivoDaChave(t *testing.T) {
	k, p := novaChave(t)
	again, err := LoadFile(p)
	require.NoError(t, err)
	assert.Equal(t, k.ID(), again.ID(), "id estável para a mesma chave")
	assert.Len(t, k.ID(), 16)

	require.Error(t, WriteFile(p, "00"), "nunca sobrescreve uma chave existente")

	require.NoError(t, os.Chmod(p, 0o644))
	_, err = LoadFile(p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aberta demais")

	ruim := filepath.Join(t.TempDir(), "ruim.key")
	require.NoError(t, os.WriteFile(ruim, []byte(strings.Repeat("zz", 32)), 0o600))
	_, err = LoadFile(ruim)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "zz", "erro não cita o conteúdo")

	_, err = LoadFile(filepath.Join(t.TempDir(), "nao-existe"))
	require.Error(t, err)

	_, err = New(make([]byte, 16))
	require.Error(t, err, "só AES-256")
	assert.NotContains(t, k.String(), "chave-mestra()")
}
