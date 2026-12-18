package netdiscoauth_test

import (
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/netdiscoauth"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

const dir = "../../testdata/netdisco-deployment"

func entradas() []netdiscoauth.Entry {
	return []netdiscoauth.Entry{
		{ID: 7, IP: netip.MustParseAddr("192.0.2.7"), Community: config.NewSecret("comunidade-teste-7")},
		{ID: 1, IP: netip.MustParseAddr("192.0.2.1"), Community: config.NewSecret("comunidade-teste-1")},
		{ID: 3, IP: netip.MustParseAddr("2001:db8::3"), Community: config.NewSecret("com'aspa")},
	}
}

func ler(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	return b
}

func TestBlocoArquivoOuro(t *testing.T) {
	for _, name := range []string{"sem_device_auth", "com_entradas_manuais", "com_bloco", "lista_sem_recuo"} {
		t.Run(name, func(t *testing.T) {
			got, ch, err := netdiscoauth.Render(ler(t, name+".yml"), entradas())
			require.NoError(t, err)
			golden := filepath.Join(dir, name+".golden.yml")
			if *update {
				require.NoError(t, os.WriteFile(golden, got, 0o600))
			}
			assert.Equal(t, string(ler(t, name+".golden.yml")), string(got))
			assert.True(t, ch.Any())

			// Rodar de novo não muda nada (R3).
			again, ch2, err := netdiscoauth.Render(got, entradas())
			require.NoError(t, err)
			assert.Equal(t, string(got), string(again))
			assert.False(t, ch2.Any(), "%+v", ch2)
		})
	}
}

func TestBlocoMudancas(t *testing.T) {
	_, ch, err := netdiscoauth.Render(ler(t, "com_bloco.yml"), entradas())
	require.NoError(t, err)
	assert.Equal(t, []string{"palantir-3 (2001:db8::3)", "palantir-7 (192.0.2.7)"}, ch.Added)
	assert.Equal(t, []string{"palantir-9 (192.0.2.9)"}, ch.Removed)
	assert.Equal(t, []string{"palantir-1 (192.0.2.1)"}, ch.Changed, "community trocada")
}

func TestBlocoPreservaEntradasManuais(t *testing.T) {
	got, _, err := netdiscoauth.Render(ler(t, "com_entradas_manuais.yml"), nil)
	require.NoError(t, err)
	for _, s := range []string{"comunidade-manual", "comunidade-olt", "198.51.100.0/24", "schedule:", "discoverall:"} {
		assert.Contains(t, string(got), s)
	}
	assert.Contains(t, string(got), "# BEGIN palantir")
}

func TestBlocoRecusado(t *testing.T) {
	for name, want := range map[string]string{
		"marcador_sem_par":     "marcador",
		"marcador_repetido":    "marcador",
		"device_auth_em_linha": "device_auth",
		"yaml_invalido":        "yaml",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := netdiscoauth.Render(ler(t, name+".yml"), entradas())
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), want)
			assert.NotContains(t, err.Error(), "comunidade-teste", "R10")
		})
	}
}

func TestR10_ComunidadeInvalidaNaoVaiAoErro(t *testing.T) {
	bad := []netdiscoauth.Entry{{ID: 1, IP: netip.MustParseAddr("192.0.2.1"), Community: config.NewSecret("segredo\nquebrado")}}
	_, _, err := netdiscoauth.Render(ler(t, "sem_device_auth.yml"), bad)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "segredo")

	empty := []netdiscoauth.Entry{{ID: 1, IP: netip.MustParseAddr("192.0.2.1")}}
	_, _, err = netdiscoauth.Render(ler(t, "sem_device_auth.yml"), empty)
	require.Error(t, err, "entrada sem community não vai ao arquivo")
}

func TestR10_MudancasSemComunidade(t *testing.T) {
	_, ch, err := netdiscoauth.Render(ler(t, "com_bloco.yml"), entradas())
	require.NoError(t, err)
	for _, s := range []string{ch.String(), strings.Join(ch.Added, ","), strings.Join(ch.Changed, ",")} {
		assert.NotContains(t, s, "comunidade")
	}
}

func TestBlocoLeOsTagsDoArquivo(t *testing.T) {
	got, err := netdiscoauth.Deployed(ler(t, "com_bloco.yml"))
	require.NoError(t, err)
	assert.Equal(t, map[int64]netip.Addr{1: netip.MustParseAddr("192.0.2.1"), 9: netip.MustParseAddr("192.0.2.9")}, got)
	got, err = netdiscoauth.Deployed(ler(t, "com_entradas_manuais.yml"))
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestBlocoVazioNaoTocaArquivoSemDeviceAuth(t *testing.T) {
	f, err := os.ReadFile(filepath.Join(dir, "sem_device_auth.yml"))
	require.NoError(t, err)
	out, ch, err := netdiscoauth.Render(f, nil)
	require.NoError(t, err)
	assert.Equal(t, f, out)
	assert.False(t, ch.Any())
}
