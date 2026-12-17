package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeExigeChaveMestra(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "master.key")
	_, err := deviceCredentials(nil, &configFlags{masterKey: missing})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "secret init-key")

	creds, err := deviceCredentials(nil, nil)
	require.NoError(t, err)
	assert.Nil(t, creds, "sem arquivos (testes), sem credenciais")
}
