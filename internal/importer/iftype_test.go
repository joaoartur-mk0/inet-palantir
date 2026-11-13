package importer

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestIfType(t *testing.T) {
	cases := []struct {
		platform, name, mib string
		speed               int64
		lag                 bool
		want                string
		exact               bool
	}{
		{model.PlatformHuaweiVRP, "Eth-Trunk1", "ieee8023adLag", 20000, false, ifLAG, true},
		{model.PlatformHuaweiVRP, "Eth-Trunk1", "propVirtual", 50000, false, ifLAG, true},
		{model.PlatformHuaweiVRP, "Eth-Trunk1.100", "l2vlan", 30000, false, ifVirtual, true},
		{model.PlatformHuaweiVRP, "XGigabitEthernet0/0/1.10", "l2vlan", 1000, false, ifVirtual, true},
		{model.PlatformHuaweiVRP, "Vlanif100", "propVirtual", 1000, false, ifVirtual, true},
		{model.PlatformHuaweiVRP, "LoopBack0", "softwareLoopback", 0, false, ifVirtual, true},
		{model.PlatformHuaweiVRP, "NULL0", "other", 0, false, ifVirtual, true},
		{model.PlatformHuaweiVRP, "XGigabitEthernet0/0/1", "ethernetCsmacd", 1000, false, if10GSFPP, true},
		{model.PlatformHuaweiVRP, "40GE0/0/1", "ethernetCsmacd", 40000, false, if40GQSFP, true},
		{model.PlatformHuaweiVRP, "100GE0/0/1", "ethernetCsmacd", 100000, false, if100GQSFP, true},
		{model.PlatformHuaweiVRP, "10GE1/0/1", "ethernetCsmacd", 10000, false, if10GSFPP, true},
		{model.PlatformHuaweiVRP, "25GE1/0/1", "ethernetCsmacd", 25000, false, if25GSFP28, true},
		{model.PlatformHuaweiVRP, "MEth0/0/1", "ethernetCsmacd", 10, false, if1000T, true},
		{model.PlatformHuaweiVRP, "GigabitEthernet0/0/1", "", 0, false, if1000T, true},
		{model.PlatformHuaweiVRP, "Console0/0/0", "other", 0, false, ifOther, false},
		{model.PlatformRouterOSv7, "bond1", "", 0, false, ifLAG, true},
		{model.PlatformRouterOSv7, "uplink", "", 0, true, ifLAG, true},
		{model.PlatformRouterOSv7, "br-lan", "bridge", 0, false, ifBridge, true},
		{model.PlatformRouterOSv7, "vlan-100", "l2vlan", 1000, false, ifVirtual, true},
		{model.PlatformRouterOSv7, "ether1", "ethernetCsmacd", 1000, false, if1000T, true},
		{model.PlatformRouterOSv7, "ether2", "ethernetCsmacd", 100, false, if100TX, true},
		{model.PlatformRouterOSv7, "sfp1", "ethernetCsmacd", 1000, false, if1000SFP, true},
		{model.PlatformRouterOSv7, "sfp-sfpplus1", "ethernetCsmacd", 10000, false, if10GSFPP, true},
		{model.PlatformRouterOSv7, "sfpplus1", "ethernetCsmacd", 10000, false, if10GSFPP, true},
		{model.PlatformRouterOSv7, "sfp28-1", "ethernetCsmacd", 25000, false, if25GSFP28, true},
		{model.PlatformRouterOSv7, "qsfp28-1-1", "ethernetCsmacd", 100000, false, if100GQSFP, true},
		{model.PlatformRouterOSv7, "qsfpplus1-1", "ethernetCsmacd", 40000, false, if40GQSFP, true},
		{model.PlatformRouterOSv7, "vpls-1", "other", 0, false, ifOther, false},
		{model.PlatformRouterOSv7, "eoip-1", "tunnel", 0, false, ifVirtual, true},
		{model.PlatformZTEZXAN, "smartgroup1", "ieee8023adLag", 20000, false, ifLAG, true},
		{model.PlatformZTEZXAN, "smartgroup1.100", "", 0, false, ifVirtual, true},
		{model.PlatformRouterOSv7, "bond1.100", "", 0, false, ifVirtual, true},
		{model.PlatformRouterOSv7, "vlan100", "", 0, true, ifVirtual, true},
		{model.PlatformZTEZXAN, "gpon-olt_1/2/1", "gpon", 2488, false, ifGPON, true},
		{model.PlatformZTEZXAN, "xgei_1/19/1", "ethernetCsmacd", 10000, false, if10GSFPP, true},
		{model.PlatformZTEZXAN, "gei_1/10/1", "ethernetCsmacd", 1000, false, if1000SFP, true},
		{model.PlatformZTEZXAN, "mng1", "ethernetCsmacd", 100, false, if100TX, true},
		{model.PlatformZTEZXAN, "123", "ethernetCsmacd", 10000, false, if10GSFPP, false},
		{model.PlatformZTEZXAN, "124", "ethernetCsmacd", 1000, false, if1000T, false},
		{model.PlatformZTEZXAN, "125", "ethernetCsmacd", 10, false, if100TX, false},
		{model.PlatformZTEZXAN, "126", "ethernetCsmacd", 100000, false, if100GQSFP, false},
		{model.PlatformZTEZXAN, "127", "ethernetCsmacd", 40000, false, if40GQSFP, false},
		{model.PlatformZTEZXAN, "128", "ethernetCsmacd", 0, false, ifOther, false},
		{model.PlatformDatacomDmOS, "gigabit-ethernet-1/1/1", "ethernetCsmacd", 1000, false, if1000T, true},
		{model.PlatformDatacomDmOS, "ten-gigabit-ethernet-1/1/1", "ethernetCsmacd", 10000, false, if10GSFPP, true},
		{model.PlatformDatacomDmOS, "forty-gigabit-ethernet-1/1/1", "ethernetCsmacd", 40000, false, if40GQSFP, true},
		{model.PlatformDatacomDmOS, "hundred-gigabit-ethernet-1/1/1", "ethernetCsmacd", 100000, false, if100GQSFP, true},
		{"", "eth0", "", 0, false, ifOther, false},
	}
	for _, c := range cases {
		got, exact := ifType(c.platform, model.Interface{Name: c.name, Type: c.mib, SpeedMbps: c.speed}, c.lag)
		assert.Equal(t, c.want, got, "%s %s", c.platform, c.name)
		assert.Equal(t, c.exact, exact, "%s %s", c.platform, c.name)
	}
}
