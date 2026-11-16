package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveTarget(t *testing.T) {
	dir := t.TempDir()
	alvo := filepath.Join(dir, "real.yaml")
	require.NoError(t, os.WriteFile(alvo, nil, 0o600))
	link := filepath.Join(dir, "link.yaml")
	require.NoError(t, os.Symlink("real.yaml", link))
	assert.Equal(t, alvo, resolveTarget(link))

	// Link pendente: o destino é o alvo, e o link continua link.
	pend := filepath.Join(dir, "pendente.yaml")
	require.NoError(t, os.Symlink("ainda-nao.yaml", pend))
	target := resolveTarget(pend)
	assert.Equal(t, filepath.Join(dir, "ainda-nao.yaml"), target)
	tmp, err := writeTemp(target, []byte("x"), 0o600)
	require.NoError(t, err)
	require.NoError(t, commitTemp(tmp, target))
	st, err := os.Lstat(pend)
	require.NoError(t, err)
	assert.NotZero(t, st.Mode()&os.ModeSymlink)

	// Cadeia de links pendentes: o destino é o fim da cadeia.
	require.NoError(t, os.Symlink("meio.yaml", filepath.Join(dir, "inicio.yaml")))
	require.NoError(t, os.Symlink("fim.yaml", filepath.Join(dir, "meio.yaml")))
	assert.Equal(t, filepath.Join(dir, "fim.yaml"), resolveTarget(filepath.Join(dir, "inicio.yaml")))

	assert.Equal(t, filepath.Join(dir, "comum.yaml"), resolveTarget(filepath.Join(dir, "comum.yaml")))
}
