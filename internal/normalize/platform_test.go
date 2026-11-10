package normalize

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestPlatform(t *testing.T) {
	cases := []struct {
		name string
		in   PlatformHint
		want string
	}{
		{"librenms routeros v7", PlatformHint{OS: "routeros", Version: "7.12.1"}, model.PlatformRouterOSv7},
		{"librenms routeros v6", PlatformHint{OS: "routeros", Version: "6.49.10"}, model.PlatformRouterOSv6},
		{"routeros sem versão", PlatformHint{OS: "routeros"}, ""},
		{"netdisco mikrotik", PlatformHint{Vendor: "mikrotik", Version: "7.25.1"}, model.PlatformRouterOSv7},
		{"huawei vrp", PlatformHint{OS: "vrp"}, model.PlatformHuaweiVRP},
		{"huawei VRP maiúsculo", PlatformHint{OS: "VRP"}, model.PlatformHuaweiVRP},
		{"huawei pelo fabricante", PlatformHint{Vendor: "huawei"}, model.PlatformHuaweiVRP},
		{"zte c320", PlatformHint{OS: "zxa10", Description: "C320 Version V2.1.0 Software"}, model.PlatformZTEZXAN},
		{"zte c300", PlatformHint{OS: "zxa10", Hardware: "C300"}, model.PlatformZTEZXAN},
		{"zte c600", PlatformHint{OS: "zxa10", Description: "C600 Version V1.2 Software"}, model.PlatformZTETitan},
		{"zte c650", PlatformHint{OS: "zxa10", Hardware: "ZXA10 C650"}, model.PlatformZTETitan},
		{"zte sem modelo", PlatformHint{OS: "zxa10"}, ""},
		{"datacom librenms", PlatformHint{OS: "datacom-dmos"}, model.PlatformDatacomDmOS},
		{"datacom netdisco (razão social)", PlatformHint{Vendor: "Teracom Telematica Ltda."}, model.PlatformDatacomDmOS},
		{"datacom pela descrição", PlatformHint{Description: "DM4370 4GT+4GX+4XS (DmOS version 11.4.0)"}, model.PlatformDatacomDmOS},
		{"desconhecido", PlatformHint{OS: "linux"}, ""},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, Platform(c.in), c.name)
	}
}
