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
// já conhecidos (R3).
func (r StoreRecorder) SaveIDs(ctx context.Context, name string, ids model.ExternalIDs) error {
	p := store.UpsertIDMapParams{Kind: model.KindDevice, CanonicalKey: name, NetboxID: ptr32(ids.NetBox), LibrenmsID: ptr32(ids.LibreNMS)}
	if ids.NetdiscoIP.IsValid() {
		p.NetdiscoKey = new(ids.NetdiscoIP.String())
	}
	if _, err := r.Q.UpsertIDMap(ctx, p); err != nil {
		return fmt.Errorf("id_map %s: %w", name, err)
	}
	return nil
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

// LastDisabled é o instante da última desativação registrada do device.
func (r StoreRecorder) LastDisabled(ctx context.Context, netboxID int) (time.Time, bool, error) {
	v, err := int32Of(netboxID)
	if err != nil {
		return time.Time{}, false, err
	}
	at, err := r.Q.LastDisabled(ctx, v)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("última desativação do device %d: %w", netboxID, err)
	}
	return at.Time, at.Valid, nil
}
