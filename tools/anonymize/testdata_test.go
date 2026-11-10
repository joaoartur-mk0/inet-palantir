package main

import (
	"encoding/json"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Estes testes conferem os fixtures versionados, sem precisar das respostas
// brutas: qualquer valor que escape da anonimização (por edição manual ou
// regra nova) quebra o make test.

var fixtureDirs = []string{"../../testdata/netdisco", "../../testdata/librenms"}

type visit func(path, key string, v any)

func walkFixtures(t *testing.T, fn visit) {
	t.Helper()
	n := 0
	for _, dir := range fixtureDirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
				return err
			}
			b, err := os.ReadFile(path) //nolint:gosec // fixtures do repositório
			if err != nil {
				return err
			}
			var v any
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			n++
			walkValue(path, "", v, fn)
			return nil
		})
		require.NoError(t, err)
	}
	require.Positive(t, n, "nenhum fixture encontrado")
}

func walkValue(path, key string, v any, fn visit) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			fn(path, "", k) // chaves também podem ser IPs ou MACs
			walkValue(path, k, e, fn)
		}
	case []any:
		for _, e := range x {
			walkValue(path, key, e, fn)
		}
	default:
		fn(path, key, v)
	}
}

func TestFixturesSoUsamIPsFicticios(t *testing.T) {
	walkFixtures(t, func(path, key string, v any) {
		s, ok := v.(string)
		if !ok {
			return
		}
		for _, m := range ipv4InText.FindAllString(s, -1) {
			ip, err := netip.ParseAddr(m)
			if err != nil {
				continue // versões e OIDs, como 280.36.1.2
			}
			assert.True(t, FakeIPv4(ip) || KeptIPv4(ip), "%s: %s tem IPv4 fora das faixas fictícias", path, key)
		}
		if ip, err := netip.ParseAddr(s); err == nil && ip.Is6() {
			ok := netip.MustParsePrefix("2001:db8::/32").Contains(ip) || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast()
			assert.True(t, ok, "%s: %s tem IPv6 fora de 2001:db8::/32", path, key)
		}
		if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is6() {
			assert.True(t, netip.MustParsePrefix("2001:db8::/32").Contains(p.Addr()), "%s: %s tem prefixo IPv6 real", path, key)
		}
	})
}

var fakeMAC = regexp.MustCompile(`^(?i)(02[:-]?00[:-]?00|0200[.-]00)`)

func TestFixturesSoUsamMACsFicticios(t *testing.T) {
	walkFixtures(t, func(path, key string, v any) {
		s, ok := v.(string)
		if !ok {
			return
		}
		isMAC := macColon.MatchString(s) || macDotted.MatchString(s) ||
			((key == "ifPhysAddress" || key == "mac") && macPlain.MatchString(s))
		if isMAC {
			assert.Regexp(t, fakeMAC, s, "%s: %s tem MAC real", path, key)
		}
		for _, m := range macInText.FindAllString(s, -1) {
			assert.Regexp(t, fakeMAC, m, "%s: %s tem MAC real no texto", path, key)
		}
	})
}

func TestR10_FixturesSemCredencial(t *testing.T) {
	secrets := map[string]bool{}
	for _, r := range []Rules{librenmsDevice, netdiscoDevice} {
		for k, c := range r {
			if c == Secret {
				secrets[k] = true
			}
		}
	}
	walkFixtures(t, func(path, key string, v any) {
		if !secrets[key] {
			return
		}
		assert.True(t, v == nil || v == "" || v == Redacted, "%s: %s não está redigido", path, key)
	})
}

var fakeSerial = regexp.MustCompile(`^SN\d{8}$`)

func TestFixturesSemSerialNemCoordenada(t *testing.T) {
	walkFixtures(t, func(path, key string, v any) {
		switch key {
		case "serial", "entPhysicalSerialNum", "remote_serial":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				assert.Regexp(t, fakeSerial, s, "%s: %s tem serial real", path, key)
			}
		case "lat", "lng":
			assert.Nil(t, v, "%s: %s tem coordenada", path, key)
		}
	})
}
