package normalize

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestCanonicalIfName(t *testing.T) {
	cases := []struct {
		platform, in, want string
	}{
		// Seção 4.4 de docs/desenvolvimento.md.
		{model.PlatformHuaweiVRP, "GE0/0/1", "GigabitEthernet0/0/1"},
		{model.PlatformHuaweiVRP, "GigabitEthernet0/0/1", "GigabitEthernet0/0/1"},
		{model.PlatformHuaweiVRP, "Eth-Trunk1", "Eth-Trunk1"},
		{model.PlatformHuaweiVRP, "Eth-Trunk 1", "Eth-Trunk1"},
		{model.PlatformRouterOSv7, "sfp-sfpplus1", "sfp-sfpplus1"},
		{model.PlatformRouterOSv7, "sfp-sfpplus1 (comentário)", "sfp-sfpplus1"},
		{model.PlatformZTEZXAN, "gpon-olt_1/2/1", "gpon-olt_1/2/1"},
		{model.PlatformZTEZXAN, "gpon_1/2/1", "gpon-olt_1/2/1"},
		{model.PlatformZTETitan, "gpon_olt-1/1/1", "gpon_olt-1/1/1"},

		// Huawei: abreviações, caixa e espaços.
		{model.PlatformHuaweiVRP, "XGE0/0/1", "XGigabitEthernet0/0/1"},
		{model.PlatformHuaweiVRP, "xgigabitethernet0/0/1", "XGigabitEthernet0/0/1"},
		{model.PlatformHuaweiVRP, "GigabitEthernet 0/0/1", "GigabitEthernet0/0/1"},
		{model.PlatformHuaweiVRP, "XGigabitEthernet0/0/1.100", "XGigabitEthernet0/0/1.100"},
		{model.PlatformHuaweiVRP, "Eth-Trunk1.300", "Eth-Trunk1.300"},
		{model.PlatformHuaweiVRP, "eth-trunk1", "Eth-Trunk1"},
		{model.PlatformHuaweiVRP, "100GE0/0/1", "100GE0/0/1"},
		{model.PlatformHuaweiVRP, "40GE0/0/3", "40GE0/0/3"},
		{model.PlatformHuaweiVRP, "vlanif100", "Vlanif100"},
		{model.PlatformHuaweiVRP, "Vlanif 100", "Vlanif100"},
		{model.PlatformHuaweiVRP, "MEth0/0/1", "MEth0/0/1"},
		{model.PlatformHuaweiVRP, "Eth0/0/1", "Ethernet0/0/1"},
		{model.PlatformHuaweiVRP, "Ethernet0/0/1", "Ethernet0/0/1"},
		{model.PlatformHuaweiVRP, "Loopback0", "LoopBack0"},
		{model.PlatformHuaweiVRP, "NULL0", "NULL0"},
		{model.PlatformHuaweiVRP, "InLoopBack0", "InLoopBack0"},

		// MikroTik: nomes sensíveis a caixa, mantidos.
		{model.PlatformRouterOSv6, "ether1", "ether1"},
		{model.PlatformRouterOSv7, "vlan25-pppoe", "vlan25-pppoe"},
		{model.PlatformRouterOSv7, " ether2 ", "ether2"},

		// ZTE ZXAN (C300/C320).
		{model.PlatformZTEZXAN, "epon_1/2/1", "epon-olt_1/2/1"},
		{model.PlatformZTEZXAN, "gpon-onu_1/2/1:10", "gpon-onu_1/2/1:10"},
		{model.PlatformZTEZXAN, "gei_1/19/1", "gei_1/19/1"},
		{model.PlatformZTEZXAN, "xgei_1/19/1", "xgei_1/19/1"},
		{model.PlatformZTEZXAN, "smartgroup1", "smartgroup1"},
		{model.PlatformZTEZXAN, "GPON_1/2/1", "gpon-olt_1/2/1"},

		// Datacom DmOS.
		{model.PlatformDatacomDmOS, "gigabit-ethernet-1/1/8", "gigabit-ethernet-1/1/8"},
		{model.PlatformDatacomDmOS, "gigabit-ethernet 1/1/8", "gigabit-ethernet-1/1/8"},
		{model.PlatformDatacomDmOS, "Ten-Gigabit-Ethernet-1/1/3", "ten-gigabit-ethernet-1/1/3"},

		// Platform desconhecida: só tira espaços.
		{"", " Port 1 ", "Port 1"},
		{"desconhecida", "GE0/0/1", "GE0/0/1"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, CanonicalIfName(c.platform, c.in), "%s %q", c.platform, c.in)
	}
}

// Os nomes reais dos fixtures (testdata/) são estáveis: o nome canônico de
// um nome canônico não muda, e os nomes que o LibreNMS e o Netdisco já
// mandam no formato completo ficam como estão.
func TestCanonicalIfNameNosFixtures(t *testing.T) {
	cases := []struct {
		file, platform, key string
		unchanged           bool
	}{
		{"librenms/sw-huawei/ports.json", model.PlatformHuaweiVRP, "ifName", true},
		{"librenms/sw-datacom/ports.json", model.PlatformDatacomDmOS, "ifName", true},
		{"librenms/olt-zte/ports.json", model.PlatformZTEZXAN, "ifName", false},
		{"netdisco/sw-huawei/ports.json", model.PlatformHuaweiVRP, "port", true},
		{"netdisco/rb-mikrotik/ports.json", model.PlatformRouterOSv7, "port", true},
	}
	for _, c := range cases {
		names := fixtureNames(t, c.file, c.key)
		require.NotEmpty(t, names, c.file)
		for _, n := range names {
			got := CanonicalIfName(c.platform, n)
			assert.Equal(t, got, CanonicalIfName(c.platform, got), "%s: %q não é estável", c.file, n)
			if c.unchanged {
				assert.Equal(t, n, got, "%s: %q", c.file, n)
			}
		}
	}
}

func fixtureNames(t *testing.T, file, key string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", file))
	require.NoError(t, err)
	var raw json.RawMessage = b
	var ports []map[string]any
	var wrapped struct {
		Ports []map[string]any `json:"ports"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Ports != nil {
		ports = wrapped.Ports
	} else {
		require.NoError(t, json.Unmarshal(raw, &ports))
	}
	var out []string
	for _, p := range ports {
		if s, ok := p[key].(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func TestDeviceKey(t *testing.T) {
	cases := map[string]string{
		"RB-CENTRO-01":             "RB-CENTRO-01",
		"rb-centro-01":             "RB-CENTRO-01",
		"rb-centro-01.exemplo.net": "RB-CENTRO-01",
		" SW-01 ":                  "SW-01",
		"192.0.2.1":                "192.0.2.1",
		"":                         "",
	}
	for in, want := range cases {
		assert.Equal(t, want, DeviceKey(in), in)
	}
}
