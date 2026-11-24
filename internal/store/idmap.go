package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// idMapReader são as consultas de id_map usadas para escolher a chave.
type idMapReader interface {
	GetDeviceIDMapByNetBoxID(ctx context.Context, netboxID *int32) (IDMap, error)
	GetIDMap(ctx context.Context, arg GetIDMapParams) (IDMap, error)
}

// DeviceIDMapKey escolhe a chave de id_map de um device: a da linha com o
// mesmo netbox_id, se houver (o device pode ter sido renomeado); senão o
// nome, a menos que o nome já seja de outro netbox_id (o mesmo nome em
// outro site, ou um device recriado com o nome de um excluído cuja remoção
// ainda depende da linha), caso em que vira "<nome>#<id>". A importação e o
// provisionamento usam a mesma regra.
func DeviceIDMapKey(ctx context.Context, q idMapReader, kind, name string, netboxID *int32) (string, error) {
	if netboxID == nil {
		return name, nil
	}
	m, err := q.GetDeviceIDMapByNetBoxID(ctx, netboxID)
	if err == nil {
		return m.CanonicalKey, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("id_map do device %d: %w", *netboxID, err)
	}
	m, err = q.GetIDMap(ctx, GetIDMapParams{Kind: kind, CanonicalKey: name})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return name, nil
	case err != nil:
		return "", fmt.Errorf("id_map %s: %w", name, err)
	case m.NetboxID != nil && *m.NetboxID != *netboxID:
		return fmt.Sprintf("%s#%d", name, *netboxID), nil
	}
	return name, nil
}
