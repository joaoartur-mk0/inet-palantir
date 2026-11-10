package sources

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

func TestR11_ReadDevicesSeparaFalhas(t *testing.T) {
	items := []int{1, 2, 3, 4}
	var failed []int
	results, failures := ReadDevices(context.Background(), items, 2, strconv.Itoa,
		func(_ context.Context, i int) (string, error) {
			if i == 3 {
				return "", errors.New("timeout")
			}
			return "dev" + strconv.Itoa(i), nil
		}, func(i int, _ error) { failed = append(failed, i) })

	assert.Equal(t, []model.Failure{{Device: "3", Error: "timeout"}}, failures)
	assert.Equal(t, []int{3}, failed)
	assert.Equal(t, "dev1", *results[0])
	assert.Nil(t, results[2])
	assert.Equal(t, "dev4", *results[3])
}

func TestR12_ReadDevicesLimitaConcorrencia(t *testing.T) {
	var now, peak atomic.Int32
	items := make([]int, 12)
	ReadDevices(context.Background(), items, 3, strconv.Itoa, func(context.Context, int) (int, error) {
		n := now.Add(1)
		defer now.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		return 0, nil
	}, nil)
	assert.LessOrEqual(t, peak.Load(), int32(3))
}

func TestReadDevicesContextoCancelado(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, failures := ReadDevices(ctx, []int{1, 2}, 1, strconv.Itoa, func(ctx context.Context, _ int) (int, error) {
		return 0, ctx.Err()
	}, nil)
	assert.Len(t, failures, 2)
}

func TestUpDownEVLANID(t *testing.T) {
	assert.Nil(t, UpDown(""))
	assert.True(t, *UpDown("up"))
	assert.False(t, *UpDown("Down"))
	assert.False(t, *UpDown("lowerLayerDown"))
	_, ok := VLANID(0)
	assert.False(t, ok)
	_, ok = VLANID(4095)
	assert.False(t, ok)
	v, ok := VLANID(4094)
	assert.True(t, ok)
	assert.Equal(t, uint16(4094), v)
}

func TestUniqueNames(t *testing.T) {
	names := map[int]string{1: "MikroTik", 2: "mikrotik.exemplo.net", 3: "SW-01"}
	ips := map[int]string{1: "192.0.2.10", 2: "192.0.2.11", 3: "192.0.2.3"}
	UniqueNames(names, func(k int) string { return ips[k] })
	assert.Equal(t, map[int]string{1: "MikroTik@192-0-2-10", 2: "mikrotik@192-0-2-11.exemplo.net", 3: "SW-01"}, names)
	assert.NotEqual(t, normalize.DeviceKey(names[1]), normalize.DeviceKey(names[2]))
}
