package normalize

import (
	"regexp"
	"strings"
)

var reSubInterface = regexp.MustCompile(`\.\d+$`)

// virtualPrefixes são os nomes de interface lógica das plataformas da rede
// (VLAN, VPLS, túneis, bridge, loopback, sessões PPP/L2TP).
var virtualPrefixes = []string{
	"vlan", "vpls", "eoip", "gre", "ipip", "6to4", "bridge", "loopback", "inloopback", "null",
	"pppoe-", "l2tp-", "pptp-", "sstp-", "ovpn-", "wg", "wireguard", "tunnel", "nve", "vbdif",
}

var lagPrefixes = []string{"eth-trunk", "bond", "smartgroup", "port-channel"}

// VirtualInterface diz se a interface é lógica (VLAN, VPLS, túnel, bridge,
// loopback, subinterface), pelo tipo IF-MIB ou pelo nome. Interface lógica
// não tem cabo e enxerga vários vizinhos no mesmo domínio L2; LAG não é
// lógica aqui (tem um vizinho por ponta, como a porta física).
func VirtualInterface(ifType, name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if !reSubInterface.MatchString(low) {
		for _, p := range lagPrefixes {
			if strings.HasPrefix(low, p) {
				return false // o Huawei informa o Eth-Trunk como propVirtual
			}
		}
	}
	switch ifType {
	case "l2vlan", "l3ipvlan", "propVirtual", "tunnel", "softwareLoopback", "bridge", "mplsTunnel", "ppp":
		return true
	}
	if low == "" {
		return false
	}
	if reSubInterface.MatchString(low) {
		return true
	}
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

var wirelessPrefixes = []string{"wlan", "wifi", "w60g", "wl-"}

// WirelessInterface diz se a interface é de rádio, pelo tipo IF-MIB ou pelo
// nome. A base de um rádio ponto-multiponto vê várias estações na mesma
// interface.
func WirelessInterface(ifType, name string) bool {
	if ifType == "ieee80211" {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(name))
	for _, p := range wirelessPrefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}
