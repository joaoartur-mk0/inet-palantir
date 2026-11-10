package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func runArgs(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestHelpListaTodosOsSubcomandos(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		code, out, _ := runArgs(t, flag)
		assert.Equal(t, 0, code, flag)
		for _, c := range []string{"serve", "migrate", "collect", "import", "provision", "reconcile", "fakeserver"} {
			assert.Contains(t, out, c, "%s deve listar %s", flag, c)
		}
	}
}

func TestSemArgumentosMostraUsoEFalha(t *testing.T) {
	code, out, errOut := runArgs(t)
	assert.Equal(t, 2, code)
	assert.Empty(t, out)
	assert.Contains(t, errOut, "Uso:")
}

func TestVersao(t *testing.T) {
	code, out, _ := runArgs(t, "--version")
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "palantir "+version)
	assert.Contains(t, out, commit)
}

func TestComandoDesconhecido(t *testing.T) {
	code, _, errOut := runArgs(t, "apagar-tudo")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, `comando desconhecido "apagar-tudo"`)
}

func TestComandoNaoImplementadoInformaVersao(t *testing.T) {
	code, _, errOut := runArgs(t, "reconcile")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "não implementado")
	assert.Contains(t, errOut, "0.5")
}

func TestErroDeUsoSaiComCodigo2(t *testing.T) {
	code, _, errOut := runArgs(t, "migrate", "--confg", "x.yaml")
	assert.Equal(t, 2, code, errOut)
	code, _, errOut = runArgs(t, "serve", "/etc/inet-palantir/config.yaml")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "argumento inesperado")
	code, _, _ = runArgs(t, "collect", "--help")
	assert.Equal(t, 0, code)
}
