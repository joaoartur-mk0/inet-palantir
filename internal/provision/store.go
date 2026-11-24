package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// pendingSource é a origem das pendências do provisionamento.
const pendingSource = "provision"

// StoreRecorder grava o provisionamento no banco do Palantir.
type StoreRecorder struct{ Q store.Querier }

var _ Recorder = StoreRecorder{}

func int32Of(n int) (int32, error) {
	if n < 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("id %d fora do intervalo", n)
	}
	return int32(n), nil
}

func ptr32(n int) *int32 {
	v, err := int32Of(n)
	if err != nil || v == 0 {
		return nil
	}
	return &v
}

// LogAction grava uma linha de provisioning_log.
func (r StoreRecorder) LogAction(ctx context.Context, e LogEntry) error {
	id, err := int32Of(e.NetBoxID)
	if err != nil {
		return err
	}
	detail, err := json.Marshal(e.Detail)
	if err != nil {
		return fmt.Errorf("detalhe do provisioning_log: %w", err)
	}
	return r.Q.InsertProvisioningLog(ctx, store.InsertProvisioningLogParams{
		NetboxID: id, Target: string(e.Target), Action: string(e.Action), Mode: string(e.Mode), Result: e.Result, Detail: detail,
	})
}

// OpenPending abre (ou atualiza) a pendência do objeto.
func (r StoreRecorder) OpenPending(ctx context.Context, kind, key string, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("detalhe da pendência: %w", err)
	}
	if err := r.Q.UpsertPendingItem(ctx, store.UpsertPendingItemParams{Kind: kind, ObjectKey: key, ObservedValue: raw, Source: pendingSource}); err != nil {
		return fmt.Errorf("pendência %s %s: %w", kind, key, err)
	}
	return nil
}

// ResolvePending fecha a pendência aberta do objeto, se houver.
func (r StoreRecorder) ResolvePending(ctx context.Context, kind, key string) error {
	if _, err := r.Q.ResolvePendingItem(ctx, store.ResolvePendingItemParams{Kind: kind, ObjectKey: key}); err != nil {
		return fmt.Errorf("fechar pendência %s %s: %w", kind, key, err)
	}
	return nil
}

// SaveIDs grava o vínculo do device em id_map; valores vazios não apagam os
// já conhecidos (R3). A linha é a do mesmo netbox_id, se houver; um nome
// repetido em outro site (outro netbox_id) ganha chave própria, para um
// device não sobrescrever o vínculo do outro.
func (r StoreRecorder) SaveIDs(ctx context.Context, name string, ids model.ExternalIDs) error {
	key, err := r.idMapKey(ctx, name, ids.NetBox)
	if err != nil {
		return err
	}
	p := store.UpsertIDMapParams{Kind: model.KindDevice, CanonicalKey: key, NetboxID: ptr32(ids.NetBox), LibrenmsID: ptr32(ids.LibreNMS)}
	if ids.NetdiscoIP.IsValid() {
		p.NetdiscoKey = new(ids.NetdiscoIP.String())
	}
	if _, err := r.Q.UpsertIDMap(ctx, p); err != nil {
		return fmt.Errorf("id_map %s: %w", name, err)
	}
	return nil
}

func (r StoreRecorder) idMapKey(ctx context.Context, name string, netboxID int) (string, error) {
	id := ptr32(netboxID)
	if id == nil {
		return name, nil
	}
	m, err := r.Q.GetDeviceIDMapByNetBoxID(ctx, id)
	if err == nil {
		return m.CanonicalKey, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("id_map do device %d: %w", netboxID, err)
	}
	m, err = r.Q.GetIDMap(ctx, store.GetIDMapParams{Kind: model.KindDevice, CanonicalKey: name})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return name, nil
	case err != nil:
		return "", fmt.Errorf("id_map %s: %w", name, err)
	case m.NetboxID != nil && *m.NetboxID != *id:
		return fmt.Sprintf("%s#%d", name, netboxID), nil
	}
	return name, nil
}

// IDsByNetBoxID acha o vínculo de um device pelo id do NetBox.
func (r StoreRecorder) IDsByNetBoxID(ctx context.Context, id int) (string, model.ExternalIDs, bool, error) {
	v, err := int32Of(id)
	if err != nil {
		return "", model.ExternalIDs{}, false, err
	}
	m, err := r.Q.GetDeviceIDMapByNetBoxID(ctx, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", model.ExternalIDs{}, false, nil
	}
	if err != nil {
		return "", model.ExternalIDs{}, false, fmt.Errorf("id_map do device %d: %w", id, err)
	}
	ids := model.ExternalIDs{NetBox: id}
	if m.LibrenmsID != nil {
		ids.LibreNMS = int(*m.LibrenmsID)
	}
	if m.NetdiscoKey != nil {
		if a, err := netip.ParseAddr(*m.NetdiscoKey); err == nil {
			ids.NetdiscoIP = a
		}
	}
	return m.CanonicalKey, ids, true, nil
}

// LastMarker é o último marco de saída registrado do device.
func (r StoreRecorder) LastMarker(ctx context.Context, netboxID int, mode model.Mode) (ActionKind, time.Time, bool, error) {
	v, err := int32Of(netboxID)
	if err != nil {
		return "", time.Time{}, false, err
	}
	m, err := r.Q.LastMarker(ctx, store.LastMarkerParams{NetboxID: v, Mode: string(mode)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("marco de saída do device %d: %w", netboxID, err)
	}
	return ActionKind(m.Action), m.CreatedAt.Time, true, nil
}

// OtherDevicesWithLibreNMSID lista os outros devices ligados ao mesmo
// device do LibreNMS no id_map.
func (r StoreRecorder) OtherDevicesWithLibreNMSID(ctx context.Context, libreID, exceptNetBoxID int) ([]int, error) {
	l, err := int32Of(libreID)
	if err != nil {
		return nil, err
	}
	e, err := int32Of(exceptNetBoxID)
	if err != nil {
		return nil, err
	}
	ids, err := r.Q.OtherDevicesWithLibreNMSID(ctx, store.OtherDevicesWithLibreNMSIDParams{LibrenmsID: &l, ExceptNetboxID: &e})
	if err != nil {
		return nil, fmt.Errorf("id_map do librenms_id %d: %w", libreID, err)
	}
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		out = append(out, int(id))
	}
	return out, nil
}

// FirstDiscover informa se há exatamente um discover com sucesso (apply)
// do device: o que acabou de ser registrado.
func (r StoreRecorder) FirstDiscover(ctx context.Context, netboxID int) (bool, error) {
	v, err := int32Of(netboxID)
	if err != nil {
		return false, err
	}
	n, err := r.Q.CountDiscovers(ctx, v)
	if err != nil {
		return false, fmt.Errorf("discovers do device %d: %w", netboxID, err)
	}
	return n == 1, nil
}
