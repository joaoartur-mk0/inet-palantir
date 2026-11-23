package config

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rules(t *testing.T) Import {
	t.Helper()
	i := Import{
		OutputDir: "/tmp/x",
		Sites: []SiteRule{
			{Site: "pop-centro", Name: "-CENTRO-"},
			{Site: "pop-norte", Subnets: []string{"198.51.100.0/24"}},
			{Site: "pop-sul", Subnets: []string{" 203.0.113.7 ", "2001:db8::1", "::ffff:198.18.0.0/120"}},
		},
		Roles: []RoleRule{
			{Role: "olt", Platforms: []string{"zte-zxan", "zte-titan"}},
			{Role: "switch", Platforms: []string{"huawei-vrp", "datacom-dmos"}},
			{Role: "rb", Name: "^RB-"},
			{Role: "rb", Model: "^(RB|CCR|CRS)"},
		},
	}
	require.NoError(t, i.Prepare())
	return i
}

func TestImportSiteFor(t *testing.T) {
	i := rules(t)
	cases := []struct {
		name, ip, site, rule string
		ok                   bool
	}{
		{"SW-CENTRO-01", "192.0.2.2", "pop-centro", "import.sites[0] (nome)", true},
		{"sw-centro-01", "", "pop-centro", "import.sites[0] (nome)", true}, // sem caixa
		{"DEV-06", "198.51.100.1", "pop-norte", "import.sites[1] (sub-rede)", true},
		{"DEV-07", "203.0.113.7", "pop-sul", "import.sites[2] (sub-rede)", true}, // IP sozinho vale /32
		{"DEV-08", "203.0.113.8", "", "", false},
		{"DEV-09", "2001:db8::1", "pop-sul", "import.sites[2] (sub-rede)", true},
		{"DEV-10", "198.18.0.9", "pop-sul", "import.sites[2] (sub-rede)", true}, // IPv4 mapeado em IPv6
		{"DEV-02", "192.0.2.9", "", "", false},
		{"DEV-02", "", "", "", false},
	}
	for _, c := range cases {
		var ip netip.Addr
		if c.ip != "" {
			ip = netip.MustParseAddr(c.ip)
		}
		site, rule, ok := i.SiteFor(c.name, ip)
		assert.Equal(t, c.ok, ok, c.name)
		assert.Equal(t, c.site, site, c.name)
		assert.Equal(t, c.rule, rule, c.name)
	}
}

func TestImportRoleFor(t *testing.T) {
	i := rules(t)
	cases := []struct{ name, platform, model, role string }{
		{"DEV-02", "zte-zxan", "", "olt"},
		{"DEV-06", "huawei-vrp", "S6720", "switch"},
		{"RB-CENTRO-01", "routeros-v7", "", "rb"},
		{"DEV-23", "routeros-v7", "RB3011UiAS", "rb"},
		{"DEV-99", "routeros-v7", "hEX", ""},
	}
	for _, c := range cases {
		role, _, ok := i.RoleFor(c.name, c.platform, c.model)
		assert.Equal(t, c.role != "", ok, c.name)
		assert.Equal(t, c.role, role, c.name)
	}
}

func TestImportRegrasInvalidas(t *testing.T) {
	i := Import{
		Sites: []SiteRule{{Site: "", Name: "("}, {Site: "a"}, {Site: "b", Subnets: []string{"nao-e-rede"}}, {Site: "c", Subnets: []string{"::ffff:0.0.0.0/90"}}},
		Roles: []RoleRule{{Role: "x"}, {Role: "", Model: "["}},
	}
	errs := i.compile()
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	assert.Contains(t, msgs, "import.sites[0].site: obrigatório")
	assert.Contains(t, msgs, "import.sites[1]: informe name ou subnets")
	assert.Contains(t, msgs, `import.sites[2].subnets: "nao-e-rede" inválida: use uma sub-rede em CIDR (10.0.0.0/24) ou um IP (10.0.0.1)`)
	assert.Contains(t, msgs, "import.roles[0]: informe platforms, model ou name")
	assert.Contains(t, msgs, "import.roles[1].role: obrigatório")
	assert.Contains(t, msgs, `import.sites[3].subnets: "::ffff:0.0.0.0/90" inválida: use uma sub-rede em CIDR (10.0.0.0/24) ou um IP (10.0.0.1)`)
	require.Len(t, msgs, 8) // + as duas expressões inválidas
	require.Error(t, i.Prepare())
}

func TestImportRegrasSemPrepareNaoCasam(t *testing.T) {
	i := Import{Sites: []SiteRule{{Site: "a", Name: "."}}, Roles: []RoleRule{{Role: "r", Name: "."}}}
	_, _, ok := i.SiteFor("X", netip.Addr{})
	assert.False(t, ok)
	_, _, ok = i.RoleFor("X", "", "")
	assert.False(t, ok)
}

func TestImportSlugInvalido(t *testing.T) {
	i := Import{
		Sites: []SiteRule{{Site: "pop inet", Name: "X"}},
		Roles: []RoleRule{{Role: "rb ", Name: "X"}},
	}
	var msgs []string
	for _, e := range i.compile() {
		msgs = append(msgs, e.Error())
	}
	assert.Contains(t, msgs, `import.sites[0].site: "pop inet" não é um slug do NetBox (use letras, números, - e _)`)
	assert.Contains(t, msgs, `import.roles[0].role: "rb " não é um slug do NetBox (use letras, números, - e _)`)
}
