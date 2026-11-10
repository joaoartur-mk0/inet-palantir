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

func loadObservation(t *testing.T, src string) *model.Observation {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", src, "observation.golden.json"))
	require.NoError(t, err)
	var o model.Observation
	require.NoError(t, json.Unmarshal(b, &o))
	return &o
}

// O mesmo Huawei aparece no Netdisco e no LibreNMS da amostra (mesmo IP
// fictício): a mescla junta os dois e casa as portas.
func TestMergeDasObservacoesDosFixtures(t *testing.T) {
	nd := loadObservation(t, "netdisco")
	ln := loadObservation(t, "librenms")

	v := Merge(nd, ln)

	var huawei *model.Device
	for i, d := range v.Devices {
		if d.Platform == model.PlatformHuaweiVRP {
			require.Nil(t, huawei, "um só Huawei depois da mescla")
			huawei = &v.Devices[i]
		}
	}
	require.NotNil(t, huawei)
	assert.Equal(t, model.OriginLibreNMS, huawei.FieldOrigins["serial"])
	assert.Equal(t, 4, huawei.IDs.LibreNMS)
	assert.True(t, huawei.IDs.NetdiscoIP.IsValid())

	both := 0
	for _, it := range v.Interfaces {
		if it.Device == huawei.Name && it.FieldOrigins["ifindex"] == model.OriginLibreNMS && it.FieldOrigins["tagged_vlans"] == model.OriginNetdisco {
			both++
		}
	}
	assert.Positive(t, both, "portas com dados das duas fontes")
	assert.Len(t, v.Devices, len(nd.Devices)+len(ln.Devices)-1)

	again := Merge(ln, nd)
	a, _ := json.Marshal(v)
	b, _ := json.Marshal(again)
	assert.JSONEq(t, string(a), string(b))
}
