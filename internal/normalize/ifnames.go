package normalize

import (
	"net/netip"
	"regexp"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// DeviceKey é a forma de comparar nomes de device entre fontes: em
// maiúsculas e sem domínio (desenvolvimento.md, seção 4.4). Um IP fica
// como está.
func DeviceKey(name string) string {
	n := strings.TrimSpace(name)
	if _, err := netip.ParseAddr(n); err == nil {
		return n
	}
	base, _, _ := strings.Cut(n, ".")
	return strings.ToUpper(base)
}

// CanonicalIfName devolve o nome canônico de uma interface, por platform,
// para casar a mesma porta vinda de fontes diferentes (seção 4.4). Platform
// desconhecida: só remove espaços nas pontas.
func CanonicalIfName(platform, name string) string {
	n := strings.TrimSpace(name)
	switch platform {
	case model.PlatformRouterOSv6, model.PlatformRouterOSv7:
		return routerOSName(n)
	case model.PlatformHuaweiVRP:
		return huaweiName(n)
	case model.PlatformZTEZXAN:
		return zxanName(n)
	case model.PlatformDatacomDmOS:
		return datacomName(n)
	}
	return n
}

// routerOSName tira o comentário que algumas fontes acrescentam ao nome
// ("sfp-sfpplus1 (uplink)"). Nomes do RouterOS diferenciam caixa.
func routerOSName(n string) string {
	if i := strings.Index(n, " ("); i > 0 && strings.HasSuffix(n, ")") {
		return strings.TrimSpace(n[:i])
	}
	return n
}

// typeAndNumber separa o tipo da numeração: "XGigabitEthernet0/0/1.100",
// "100GE0/0/1", "Eth-Trunk 1".
var typeAndNumber = regexp.MustCompile(`^(\d*[A-Za-z][A-Za-z-]*?)[ ]*(\d[\d/.:]*)$`)

var huaweiTypes = map[string]string{
	"ge":               "GigabitEthernet",
	"gigabitethernet":  "GigabitEthernet",
	"xge":              "XGigabitEthernet",
	"xgigabitethernet": "XGigabitEthernet",
	"eth":              "Ethernet",
	"ethernet":         "Ethernet",
	"eth-trunk":        "Eth-Trunk",
	"vlanif":           "Vlanif",
	"meth":             "MEth",
	"loopback":         "LoopBack",
	"inloopback":       "InLoopBack",
	"null":             "NULL",
	"console":          "Console",
	"tunnel":           "Tunnel",
}

var huaweiSpeedType = regexp.MustCompile(`^(?i)\d+ge$`) // 10GE, 25GE, 40GE, 100GE

func huaweiName(n string) string {
	m := typeAndNumber.FindStringSubmatch(n)
	if m == nil {
		return n
	}
	typ, num := m[1], m[2]
	if c, ok := huaweiTypes[strings.ToLower(typ)]; ok {
		typ = c
	} else if huaweiSpeedType.MatchString(typ) {
		typ = strings.ToUpper(typ)
	}
	return typ + num
}

// zxanName: nas OLTs ZXAN (C300/C320) a porta PON é gpon-olt_r/s/p; o SNMP
// e o LibreNMS mostram gpon_r/s/p.
func zxanName(n string) string {
	n = strings.ToLower(n)
	for _, p := range []string{"gpon", "epon"} {
		if rest, ok := strings.CutPrefix(n, p+"_"); ok {
			return p + "-olt_" + rest
		}
	}
	return n
}

var datacomEthernet = regexp.MustCompile(`^([a-z-]*ethernet)[ -]?(\d[\d/]*)$`)

// datacomName: DmOS usa nomes em minúsculas, com hífen antes da numeração
// (gigabit-ethernet-1/1/8).
func datacomName(n string) string {
	n = strings.ToLower(n)
	if m := datacomEthernet.FindStringSubmatch(n); m != nil {
		return m[1] + "-" + m[2]
	}
	return n
}

// WithIPSuffix distingue devices diferentes com o mesmo nome acrescentando
// o IP de gerência, antes do domínio e sem pontos ("MikroTik@192-0-2-10"),
// porque DeviceKey descarta o que vem depois do primeiro ponto. nameKey
// tira o sufixo de novo para comparar nomes entre fontes.
func WithIPSuffix(name, ip string) string {
	return WithSuffix(name, "@"+strings.ReplaceAll(ip, ".", "-"))
}

// WithSuffix acrescenta suffix ao nome antes do domínio, para que o
// sufixo conte na comparação (DeviceKey descarta o domínio).
func WithSuffix(name, suffix string) string {
	base, domain, hasDomain := strings.Cut(name, ".")
	out := base + suffix
	if hasDomain {
		out += "." + domain
	}
	return out
}
