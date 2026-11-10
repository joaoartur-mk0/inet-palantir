package normalize

import (
	"regexp"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// PlatformHint reúne o que uma fonte informa sobre o sistema do device:
// os do LibreNMS ou do Netdisco, versão, fabricante, hardware e sysDescr.
type PlatformHint struct {
	OS          string
	Version     string
	Vendor      string
	Hardware    string
	Description string
}

var zteModel = regexp.MustCompile(`\bc(\d)\d\d\b`) // C300, C320, C600, C650...

// Platform devolve o slug da platform do NetBox para o device, ou "" se não
// for possível decidir (platform desconhecida vira pendência, não palpite).
func Platform(h PlatformHint) string {
	os := strings.ToLower(strings.TrimSpace(h.OS))
	vendor := strings.ToLower(h.Vendor)
	text := strings.ToLower(h.Hardware + " " + h.Description)
	switch {
	case os == "routeros" || strings.Contains(vendor, "mikrotik"):
		major, _, _ := strings.Cut(strings.TrimSpace(h.Version), ".")
		switch major {
		case "6":
			return model.PlatformRouterOSv6
		case "7":
			return model.PlatformRouterOSv7
		}
		return ""
	case os == "vrp" || strings.Contains(vendor, "huawei"):
		return model.PlatformHuaweiVRP
	case os == "zxa10" || strings.Contains(vendor, "zte") || strings.Contains(vendor, "zhongxing"):
		// Família pelo modelo: C3xx é ZXAN; C6xx é TITAN.
		if m := zteModel.FindStringSubmatch(text); m != nil {
			switch m[1] {
			case "3":
				return model.PlatformZTEZXAN
			case "6":
				return model.PlatformZTETitan
			}
		}
		return ""
	case os == "datacom-dmos" || strings.Contains(vendor, "datacom") ||
		strings.Contains(vendor, "teracom") || strings.Contains(text, "dmos"):
		// Teracom Telematica é a razão social da Datacom (nome no Netdisco).
		return model.PlatformDatacomDmOS
	}
	return ""
}
