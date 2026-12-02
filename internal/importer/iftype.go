package importer

import (
	"regexp"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Tipos de interface do NetBox usados pela importação (enum de
// WritableInterfaceRequest.type, NetBox 4.7.4).
const (
	ifLAG      = "lag"
	ifVirtual  = "virtual"
	ifBridge   = "bridge"
	ifWireless = "other-wireless" // genérico: o padrão (802.11ac, ax...) não vem das fontes
	ifOther    = "other"
	ifGPON     = "gpon"
	if100TX    = "100base-tx"
	if1000T    = "1000base-t"
	if1000SFP  = "1000base-x-sfp"
	if10GSFPP  = "10gbase-x-sfpp"
	if25GSFP28 = "25gbase-x-sfp28"
	if40GQSFP  = "40gbase-x-qsfpp"
	if100GQSFP = "100gbase-x-qsfp28"
)

var (
	reSubIf   = regexp.MustCompile(`\.\d+$`)
	reHuaweGE = regexp.MustCompile(`^(\d+)GE\d`) // 10GE0/0/1, 40GE..., 100GE...
)

// ifType deduz o tipo da interface no NetBox (ADR 0006, item 8) pelo tipo
// IF-MIB, o nome e a velocidade. exact é false quando o resultado é um
// palpite pela velocidade ou "other": o caso vai para a planilha.
func ifType(platform string, i model.Interface, isLAG bool) (typ string, exact bool) {
	name := i.Name
	low := strings.ToLower(name)
	switch {
	// Subinterface antes de LAG: smartgroup1.100 e bond1.100 são virtuais.
	case i.Type == "l2vlan" || i.Type == "l3ipvlan" || reSubIf.MatchString(name) ||
		strings.HasPrefix(low, "vlanif") || strings.HasPrefix(low, "vlan"):
		return ifVirtual, true
	case isLAG || i.Type == "ieee8023adLag" || strings.HasPrefix(low, "eth-trunk") ||
		strings.HasPrefix(low, "smartgroup") || strings.HasPrefix(low, "bond"):
		return ifLAG, true
	case i.Type == "softwareLoopback" || strings.HasPrefix(low, "loopback") || strings.HasPrefix(low, "inloopback") ||
		strings.HasPrefix(low, "null"):
		return ifVirtual, true
	case i.Type == "bridge":
		return ifBridge, true
	case i.Type == "propVirtual" || i.Type == "tunnel":
		return ifVirtual, true
	case i.Type == "gpon" || strings.HasPrefix(low, "gpon"):
		return ifGPON, true
	case i.Type == "ieee80211" || strings.HasPrefix(low, "wlan") || strings.HasPrefix(low, "wifi"):
		return ifWireless, true
	}

	switch platform {
	case model.PlatformRouterOSv6, model.PlatformRouterOSv7:
		switch {
		case strings.HasPrefix(low, "sfp28"):
			return if25GSFP28, true
		case strings.HasPrefix(low, "qsfp28"):
			return if100GQSFP, true
		case strings.HasPrefix(low, "qsfpplus"):
			return if40GQSFP, true
		case strings.HasPrefix(low, "sfp-sfpplus"), strings.HasPrefix(low, "sfpplus"):
			return if10GSFPP, true
		case strings.HasPrefix(low, "sfp"):
			return if1000SFP, true
		case strings.HasPrefix(low, "ether") && i.SpeedMbps > 0 && i.SpeedMbps <= 100:
			return if100TX, true
		case strings.HasPrefix(low, "ether"):
			return if1000T, true
		}
	case model.PlatformHuaweiVRP:
		if m := reHuaweGE.FindStringSubmatch(name); m != nil {
			switch m[1] {
			case "10":
				return if10GSFPP, true
			case "25":
				return if25GSFP28, true
			case "40":
				return if40GQSFP, true
			case "100":
				return if100GQSFP, true
			}
		}
		switch {
		case strings.HasPrefix(name, "XGigabitEthernet"):
			return if10GSFPP, true
		case strings.HasPrefix(name, "GigabitEthernet"), strings.HasPrefix(name, "MEth"):
			return if1000T, true
		}
	case model.PlatformZTEZXAN, model.PlatformZTETitan:
		switch {
		case strings.HasPrefix(low, "xgei"):
			return if10GSFPP, true
		case strings.HasPrefix(low, "gei"):
			return if1000SFP, true
		case strings.HasPrefix(low, "mng"):
			return if100TX, true
		}
	case model.PlatformDatacomDmOS:
		switch {
		case strings.HasPrefix(low, "ten-gigabit-ethernet"):
			return if10GSFPP, true
		case strings.HasPrefix(low, "forty-gigabit-ethernet"):
			return if40GQSFP, true
		case strings.HasPrefix(low, "hundred-gigabit-ethernet"):
			return if100GQSFP, true
		case strings.HasPrefix(low, "gigabit-ethernet"):
			return if1000T, true
		}
	}

	// Palpite pela velocidade, só para portas Ethernet.
	if i.Type == "ethernetCsmacd" {
		switch {
		case i.SpeedMbps >= 100000:
			return if100GQSFP, false
		case i.SpeedMbps >= 40000:
			return if40GQSFP, false
		case i.SpeedMbps >= 10000:
			return if10GSFPP, false
		case i.SpeedMbps >= 1000:
			return if1000T, false
		case i.SpeedMbps > 0:
			return if100TX, false
		}
	}
	return ifOther, false
}
