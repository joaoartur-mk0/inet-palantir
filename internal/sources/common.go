package sources

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/normalize"
)

// ReadDevices lê cada item com read, no máximo workers ao mesmo tempo
// (R12). Falha num item vira Failure com o rótulo dele e não interrompe os
// outros (R11). Os resultados voltam na ordem dos itens; os que falharam
// ficam nil.
func ReadDevices[T, R any](ctx context.Context, items []T, workers int, label func(T) string,
	read func(context.Context, T) (R, error), onFail func(T, error)) ([]*R, []model.Failure) {
	results := make([]*R, len(items))
	errs := make([]error, len(items))
	sem := make(chan struct{}, max(workers, 1))
	var wg sync.WaitGroup
	for i, it := range items {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			r, err := read(ctx, it)
			if err != nil {
				errs[i] = err
				return
			}
			results[i] = &r
		})
	}
	wg.Wait()

	var failures []model.Failure
	for i, err := range errs {
		if err == nil {
			continue
		}
		if onFail != nil {
			onFail(items[i], err)
		}
		failures = append(failures, model.Failure{Device: label(items[i]), Error: err.Error()})
	}
	return results, failures
}

// UpDown converte o estado SNMP de uma porta (ifAdminStatus/ifOperStatus);
// nil quando a fonte não informa.
func UpDown(s string) *bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "up":
		return new(true)
	case "down", "lowerlayerdown", "notpresent":
		return new(false)
	}
	return nil
}

// VLANID valida um número de VLAN (1 a 4094).
func VLANID(v int64) (uint16, bool) {
	if v < 1 || v > 4094 {
		return 0, false
	}
	return uint16(v), true
}

// SortObservation ordena a observação, para que a saída não dependa da
// ordem das respostas.
func SortObservation(o *model.Observation) {
	slices.SortFunc(o.Devices, func(a, b model.Device) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(o.Interfaces, func(a, b model.Interface) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Name, b.Name))
	})
	slices.SortFunc(o.Links, func(a, b model.Link) int {
		return cmp.Or(cmp.Compare(a.A.Device, b.A.Device), cmp.Compare(a.A.Interface, b.A.Interface),
			cmp.Compare(a.B.Device, b.B.Device), cmp.Compare(a.B.Interface, b.B.Interface))
	})
	slices.SortFunc(o.VLANs, func(a, b model.VLAN) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(o.IPs, func(a, b model.IPAddr) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Address.String(), b.Address.String()))
	})
	slices.SortFunc(o.Failures, func(a, b model.Failure) int { return cmp.Compare(a.Device, b.Device) })
}

// UniqueNames garante nomes únicos dentro de uma observação: um nome que se
// repete (ex.: a identidade padrão "MikroTik" em vários routers) ganha o IP
// de gerência (normalize.WithIPSuffix); sem IP para distinguir, ganha um
// número ("#2"), na ordem de order. Interfaces, enlaces e IPs citam o device
// pelo nome; nomes repetidos misturariam devices.
func UniqueNames[K comparable](names map[K]string, order []K, ip func(K) string) {
	count := map[string]int{}
	for _, n := range names {
		count[normalize.DeviceKey(n)]++
	}
	for _, k := range order {
		n, ok := names[k]
		if !ok || count[normalize.DeviceKey(n)] < 2 {
			continue
		}
		if a := ip(k); a != "" && a != n {
			names[k] = normalize.WithIPSuffix(n, a)
		}
	}
	seen := map[string]int{}
	for _, k := range order {
		n, ok := names[k]
		if !ok {
			continue
		}
		key := normalize.DeviceKey(n)
		seen[key]++
		if c := seen[key]; c > 1 {
			names[k] = normalize.WithSuffix(n, "#"+strconv.Itoa(c))
		}
	}
}

// InScope decide se um device entra no escopo pelo nome original, pelo
// nome único da observação (o que o collect mostra) ou pelo IP.
func InScope(scope Scope, original, unique string, ip netip.Addr) bool {
	return scope.Match(original, ip) || scope.Match(unique, ip)
}

// Concurrent roda leituras independentes de um mesmo device ao mesmo tempo;
// o limite de requisições simultâneas continua no cliente HTTP (R12). Na
// primeira falha, cancela as demais e devolve esse erro.
func Concurrent(ctx context.Context, reads ...func(context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	for _, read := range reads {
		wg.Go(func() {
			if err := read(ctx); err != nil {
				once.Do(func() { first = err; cancel(err) })
			}
		})
	}
	wg.Wait()
	return first
}
