package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

const senhaPortal = "senha-portal-sentinela"

func TestR10_SecretSetUserGravaSoOHash(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	withSetupInput(t, senhaPortal+"\n", false)
	code, out, errOut := runArgs(t, "secret", "set-user", "noc", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "Usuário noc do portal gravado")
	assert.NotContains(t, out+errOut, senhaPortal)

	raw, err := os.ReadFile(sec)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), senhaPortal, "a senha nunca vai para o arquivo")
	assert.Contains(t, string(raw), "# segredos locais", "comentários ficam")
	loaded, err := config.Load(cfg, sec)
	require.NoError(t, err)
	require.Contains(t, loaded.Secrets.PortalUsers, "noc")
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(loaded.Secrets.PortalUsers["noc"].Reveal()), []byte(senhaPortal)))
	assert.Equal(t, "nbt_a.b", loaded.Secrets.NetBoxToken.Reveal(), "as outras chaves ficam")

	// Segundo usuário e troca de senha do primeiro.
	withSetupInput(t, "outra-senha-123\n", false)
	code, _, errOut = runArgs(t, "secret", "set-user", "chefe", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	withSetupInput(t, "senha-nova-456\n", false)
	code, _, errOut = runArgs(t, "secret", "set-user", "noc", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	loaded, err = config.Load(cfg, sec)
	require.NoError(t, err)
	assert.Len(t, loaded.Secrets.PortalUsers, 2)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(loaded.Secrets.PortalUsers["noc"].Reveal()), []byte("senha-nova-456")))

	code, out, _ = runArgs(t, "secret", "list", "--secrets", sec)
	require.Equal(t, 0, code)
	assert.Regexp(t, `portal_users\s+noc, chefe`, out)
	assert.NotContains(t, out, "$2a$")
}

func TestSecretSetUserRecusaSemGravar(t *testing.T) {
	cfg, sec := arquivosSecret(t)
	before, err := os.ReadFile(sec)
	require.NoError(t, err)
	for _, c := range []struct {
		nome, user, input string
		tty               bool
	}{
		{"senha curta", "noc", "curta\n", false},
		{"nome inválido", "no c", senhaPortal + "\n", false},
		{"senha longa demais", "noc", strings.Repeat("x", 73) + "\n", false},
	} {
		t.Run(c.nome, func(t *testing.T) {
			withSetupInput(t, c.input, c.tty)
			code, out, errOut := runArgs(t, "secret", "set-user", c.user, "--config", cfg, "--secrets", sec)
			assert.NotEqual(t, 0, code)
			assert.NotContains(t, out+errOut, c.input[:len(c.input)-1])
			after, err := os.ReadFile(sec)
			require.NoError(t, err)
			assert.Equal(t, before, after, "nada gravado")
		})
	}
	// Num terminal, as duas digitações precisam conferir.
	withSetupInput(t, "", true)
	n := 0
	setupIO.noEchoFn = func(string, io.Writer) (string, error) {
		n++
		return []string{"primeira-senha", "segunda-senha"}[n-1], nil
	}
	code, _, errOut := runArgs(t, "secret", "set-user", "noc", "--config", cfg, "--secrets", sec)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, errOut, "não conferem")
}

func TestSetPortalUserText(t *testing.T) {
	h := "$2a$12$hashficticio"
	// Seção vazia: a entrada entra logo abaixo.
	out, err := setPortalUserText([]byte("a: \"1\"\nportal_users:\nb: \"2\"\n"), "noc", h)
	require.NoError(t, err)
	assert.Equal(t, "a: \"1\"\nportal_users:\n  noc: \""+h+"\"\nb: \"2\"\n", string(out))
	// Usuário novo depois dos atuais, com a mesma indentação; comentário fica.
	out, err = setPortalUserText([]byte("portal_users:\n    ana: \"x\" # chefe\nfim: \"1\"\n"), "noc", h)
	require.NoError(t, err)
	assert.Equal(t, "portal_users:\n    ana: \"x\" # chefe\n    noc: \""+h+"\"\nfim: \"1\"\n", string(out))
	// Formato em linha não é editado.
	_, err = setPortalUserText([]byte("portal_users: {ana: \"x\"}\n"), "noc", h)
	assert.ErrorContains(t, err, "ajuste o arquivo à mão")
}
