package netbox

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// ErrFieldNotAutomatic é a mudança num campo fora da lista da R5.
var ErrFieldNotAutomatic = errors.New("campo fora da lista de campos automáticos (R5)")

// errNoDestination é o campo automático sem lugar no NetBox: a mudança é
// ignorada (ApplyResult.Skipped) sem bloquear as demais.
var errNoDestination = errors.New("sem campo de destino no NetBox para a versão de firmware (decisão pendente)")

// Apply grava no NetBox as mudanças automáticas (R5), um PATCH por device.
// Em dry-run nada é enviado: registra a intenção e devolve o plano (R2).
// Toda a lista é validada antes de qualquer gravação; um PATCH com os
// mesmos valores não muda nada (R3). O Palantir nunca apaga (R4).
func (s *Store) Apply(ctx context.Context, changes []model.Change, mode model.Mode) (model.ApplyResult, error) {
	res := model.ApplyResult{Mode: mode}
	if err := mode.Validate(); err != nil {
		return res, err
	}
	changes = uniqueChanges(changes)
	bodies, order, skipped, err := patchBodies(changes)
	if err != nil {
		return res, err
	}
	res.Skipped = skipped
	for _, sk := range skipped {
		s.log.WarnContext(ctx, "netbox: mudança ignorada", "device", sk.Change.Object, "campo", sk.Change.Field, "motivo", sk.Reason)
	}
	changes = slices.DeleteFunc(slices.Clone(changes), func(c model.Change) bool {
		return slices.ContainsFunc(skipped, func(sk model.SkippedChange) bool { return sk.Change == c })
	})

	if mode == model.DryRun {
		for _, c := range changes {
			s.log.InfoContext(ctx, "netbox (dry-run): mudança não enviada", "device", c.Object,
				"id", c.ObjectID, "campo", c.Field, "de", c.From, "para", c.To)
		}
		res.Planned = slices.Clone(changes)
		return res, nil
	}

	byDevice := map[int][]model.Change{}
	for _, c := range changes {
		byDevice[c.ObjectID] = append(byDevice[c.ObjectID], c)
	}
	var errs []error
	for _, id := range order {
		r, err := s.api.DcimDevicesPartialUpdateWithResponse(ctx, int64(id), bodies[id])
		if err == nil && r.StatusCode() != http.StatusOK {
			err = statusError(fmt.Sprintf("PATCH /api/dcim/devices/%d/", id), r.StatusCode(), r.Body)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, c := range byDevice[id] {
			s.log.InfoContext(ctx, "netbox: mudança aplicada", "device", c.Object, "id", c.ObjectID,
				"campo", c.Field, "de", c.From, "para", c.To)
		}
		res.Applied = append(res.Applied, byDevice[id]...)
	}
	return res, errors.Join(errs...)
}

// uniqueChanges tira mudanças repetidas (mesmo device, campo e valor), que
// contariam duas vezes no resultado.
func uniqueChanges(cs []model.Change) []model.Change {
	type key struct {
		id        int
		field, to string
	}
	seen := map[key]bool{}
	var out []model.Change
	for _, c := range cs {
		k := key{c.ObjectID, c.Field, c.To}
		if !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	return out
}

// patchBodies valida as mudanças e monta o corpo de cada PATCH, na ordem
// dos ids. Mudança inválida é erro de todo o lote (nada é gravado); campo
// automático sem destino no NetBox vai para skipped.
func patchBodies(changes []model.Change) (map[int]nbapi.PatchedWritableDeviceRequest, []int, []model.SkippedChange, error) {
	bodies := map[int]nbapi.PatchedWritableDeviceRequest{}
	var skipped []model.SkippedChange
	var errs []error
	type fieldKey struct {
		id    int
		field string
	}
	seen := map[fieldKey]string{}
	for _, c := range changes {
		// Duas mudanças no mesmo campo com valores diferentes: não há como
		// gravar as duas; a última não pode vencer em silêncio.
		k := fieldKey{c.ObjectID, c.Field}
		if prev, ok := seen[k]; ok {
			if prev != c.To {
				errs = append(errs, fmt.Errorf("%s: %s: mudanças conflitantes (%q e %q)", c.Object, c.Field, prev, c.To))
			}
			continue // repetida e igual: conta uma vez só
		}
		seen[k] = c.To
		if c.Kind != "device" || c.ObjectID <= 0 {
			errs = append(errs, fmt.Errorf("mudança em %s %q (id %d): só devices com id são aceitos", c.Kind, c.Object, c.ObjectID))
			continue
		}
		if !model.IsAutomatic(c.Field) {
			errs = append(errs, fmt.Errorf("%s: %s: %w", c.Object, c.Field, ErrFieldNotAutomatic))
			continue
		}
		b := bodies[c.ObjectID]
		if err := setField(&b, c); errors.Is(err, errNoDestination) {
			skipped = append(skipped, model.SkippedChange{Change: c, Reason: err.Error()})
			continue
		} else if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", c.Object, c.Field, err))
			continue
		}
		bodies[c.ObjectID] = b
	}
	if len(errs) > 0 {
		return nil, nil, nil, errors.Join(errs...)
	}
	order := make([]int, 0, len(bodies))
	for id := range bodies {
		order = append(order, id)
	}
	slices.SortFunc(order, cmp.Compare)
	return bodies, order, skipped, nil
}

func setField(b *nbapi.PatchedWritableDeviceRequest, c model.Change) error {
	cf := func(name string, v any) {
		if b.CustomFields == nil {
			b.CustomFields = &map[string]any{}
		}
		(*b.CustomFields)[name] = v
	}
	switch c.Field {
	case model.FieldSerial:
		// Serial vazio é "a fonte não informou", nunca motivo para apagar o
		// cadastrado.
		if strings.TrimSpace(c.To) == "" {
			return errors.New("serial vazio não é gravado")
		}
		b.Serial = new(strings.TrimSpace(c.To))
	case model.FieldLibreNMSID:
		if c.To == "" {
			cf("librenms_id", nil)
			return nil
		}
		n, err := strconv.Atoi(c.To)
		if err != nil || n <= 0 {
			return fmt.Errorf("id do LibreNMS inválido %q", c.To)
		}
		cf("librenms_id", n)
	case model.FieldNetdiscoIP:
		if c.To != "" {
			if _, err := netip.ParseAddr(c.To); err != nil {
				return fmt.Errorf("IP do Netdisco inválido %q", c.To)
			}
		}
		if c.To == "" {
			cf("netdisco_ip", nil) // limpar é null, como em librenms_id
			return nil
		}
		cf("netdisco_ip", c.To)
	case model.FieldLastSeen:
		t, err := time.Parse(time.RFC3339, c.To)
		if err != nil {
			return fmt.Errorf("data inválida %q (use RFC 3339)", c.To)
		}
		cf("last_seen", t.UTC().Format(time.RFC3339))
	case model.FieldFirmware:
		// O NetBox não tem campo nativo de firmware e o cadastro base ainda
		// não define um custom field para ele (decisão pendente).
		return errNoDestination
	}
	return nil
}
