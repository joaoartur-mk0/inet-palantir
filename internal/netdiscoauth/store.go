package netdiscoauth

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// DBStore é o Store sobre o banco: o cadastro com as credenciais (cifradas,
// abertas pela chave mestra) e o estado da sincronização.
type DBStore struct {
	Pool  *pgxpool.Pool
	Creds confstore.DeviceCredentials
}

var _ Store = DBStore{}

// Devices devolve os devices do cadastro ativos, com Monitorar e SNMP.
func (s DBStore) Devices(ctx context.Context) ([]Device, error) {
	cs, err := s.Creds.Communities(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(cs))
	for _, c := range cs {
		out = append(out, Device{Entry: Entry{ID: c.DeviceID, IP: c.IP, Community: c.Community}, Version: c.Version, Revision: c.Revision})
	}
	return out, nil
}

// State devolve o estado e as entradas que estão no arquivo.
func (s DBStore) State(ctx context.Context) (State, []Applied, error) {
	q := store.New(s.Pool)
	rows, err := q.GetNetdiscoAuthState(ctx)
	if err != nil {
		return State{}, nil, fmt.Errorf("ler o estado do device_auth do netdisco: %w", err)
	}
	var st State
	if len(rows) > 0 {
		r := rows[0]
		st = State{Mode: model.Mode(r.Mode), Fingerprint: r.Fingerprint, CheckedAt: r.CheckedAt.Time, WrittenAt: r.WrittenAt.Time,
			RestartedAt: r.RestartedAt.Time, RestartPending: r.RestartPending, Changes: r.Changes, Error: r.Error}
	}
	es, err := q.ListNetdiscoAuthEntries(ctx)
	if err != nil {
		return State{}, nil, fmt.Errorf("ler as entradas do device_auth do netdisco: %w", err)
	}
	applied := make([]Applied, 0, len(es))
	for _, e := range es {
		applied = append(applied, Applied{ID: e.DeviceID, IP: e.Ip, Revision: e.Revision, WrittenAt: e.WrittenAt.Time})
	}
	return st, applied, nil
}

// SaveState grava o estado e, com applied não nil, troca as entradas, na
// mesma transação.
func (s DBStore) SaveState(ctx context.Context, st State, applied []Applied) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.SaveNetdiscoAuthState(ctx, store.SaveNetdiscoAuthStateParams{
			Mode: string(st.Mode), Fingerprint: st.Fingerprint, CheckedAt: ts(st.CheckedAt), WrittenAt: ts(st.WrittenAt),
			RestartedAt: ts(st.RestartedAt), RestartPending: st.RestartPending, Changes: st.Changes, Error: st.Error,
		}); err != nil {
			return err
		}
		if applied == nil {
			return nil
		}
		if err := q.DeleteNetdiscoAuthEntries(ctx); err != nil {
			return err
		}
		for _, a := range applied {
			if err := q.InsertNetdiscoAuthEntry(ctx, store.InsertNetdiscoAuthEntryParams{
				DeviceID: a.ID, Ip: a.IP, Revision: a.Revision, WrittenAt: ts(a.WrittenAt),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("gravar o estado do device_auth do netdisco: %w", err)
	}
	return nil
}

// DeviceAuthReady diz se o discover do device do NetBox pode ser pedido
// (provision.DeviceAuthGate).
func (s DBStore) DeviceAuthReady(ctx context.Context, netboxID int) (bool, error) {
	if netboxID < 1 || netboxID > math.MaxInt32 {
		return true, nil
	}
	ok, err := store.New(s.Pool).NetdiscoAuthReady(ctx, int32(netboxID))
	if err != nil {
		return false, fmt.Errorf("conferir o device_auth do device %d do netbox: %w", netboxID, err)
	}
	return ok, nil
}

func ts(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()}
}
