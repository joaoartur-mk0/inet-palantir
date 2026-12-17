package main

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// fakeCascade é o banco, o NetBox e as ferramentas da exclusão.
type fakeCascade struct {
	rows      map[int64]*store.PortalDevice
	nb        map[int]*model.Device
	calls     []string
	purgeErr  error
	portal    model.Mode
	provision model.Mode
}

func (f *fakeCascade) DeletePortalDevice(_ context.Context, a store.DeletePortalDeviceParams) (store.PortalDevice, error) {
	r := f.rows[a.ID]
	if r == nil || r.DeletedAt.Valid {
		return store.PortalDevice{}, pgx.ErrNoRows
	}
	r.DeletedAt, r.DeletedBy = pgtype.Timestamptz{Time: time.Now(), Valid: true}, &a.UserName
	f.calls = append(f.calls, "db.delete")
	return *r, nil
}

func (f *fakeCascade) ListDeletingPortalDevices(context.Context) ([]store.PortalDevice, error) {
	var out []store.PortalDevice
	for _, r := range f.rows {
		if r.DeletedAt.Valid && r.NetboxID != nil {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *fakeCascade) FinishPortalDeviceDelete(_ context.Context, id int64) error {
	f.rows[id].NetboxID = nil
	f.calls = append(f.calls, "db.finish")
	return nil
}

func (f *fakeCascade) cascader() *cascader {
	return &cascader{
		db: f,
		removeCreds: func(context.Context, int64, string) error {
			f.calls = append(f.calls, "creds.remove")
			return nil
		},
		device: func(_ context.Context, id int) (*model.Device, error) { return f.nb[id], nil },
		purge: func(_ context.Context, _ int, del *provision.Deleted, mode model.Mode) error {
			if mode != model.Apply {
				return errors.New("dry-run chegou às ferramentas")
			}
			f.calls = append(f.calls, "tools.purge "+del.Name)
			return f.purgeErr
		},
		deleteNetBox: func(_ context.Context, id int, mode model.Mode) error {
			if mode != model.Apply {
				return errors.New("dry-run chegou ao netbox")
			}
			f.calls = append(f.calls, "netbox.delete")
			delete(f.nb, id)
			return nil
		},
		modes: func(context.Context) (model.Mode, model.Mode) { return f.portal, f.provision },
		log:   slog.New(slog.DiscardHandler),
	}
}

func newFakeCascade() *fakeCascade {
	id := int32(7)
	d := nbDev(7, "SW-SUL-01", "192.0.2.1")
	return &fakeCascade{
		rows:   map[int64]*store.PortalDevice{1: {ID: 1, MgmtIp: netip.MustParseAddr("192.0.2.1"), Name: new("SW-SUL-01"), NetboxID: &id}},
		nb:     map[int]*model.Device{7: &d},
		portal: model.Apply, provision: model.Apply,
	}
}

func TestR4_ExclusaoSoPeloPortal(t *testing.T) {
	f := newFakeCascade()
	c := f.cascader()
	row := *f.rows[1]

	_, err := c.Delete(t.Context(), row, deviceLabel(row), "SW-SUL", "chefe")
	var de *portal.DecisionError
	require.ErrorAs(t, err, &de, "sem o nome exato, nada acontece")
	assert.Empty(t, f.calls)

	msg, err := c.Delete(t.Context(), row, deviceLabel(row), " SW-SUL-01 ", "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "do NetBox, do LibreNMS e do Netdisco")
	assert.Equal(t, []string{"db.delete", "creds.remove", "tools.purge SW-SUL-01", "netbox.delete", "db.finish"}, f.calls,
		"cadastro marcado primeiro; as ferramentas saem antes do NetBox, com a identidade dele")
	assert.Empty(t, f.nb)

	_, err = c.Delete(t.Context(), row, deviceLabel(row), "SW-SUL-01", "chefe")
	require.ErrorAs(t, err, &de, "excluir de novo é recusado")
}

func TestR2_ExclusaoEmDryRunNaoGrava(t *testing.T) {
	for _, modes := range [][2]model.Mode{{model.DryRun, model.Apply}, {model.Apply, model.DryRun}} {
		f := newFakeCascade()
		f.portal, f.provision = modes[0], modes[1]
		row := *f.rows[1]
		msg, err := f.cascader().Delete(t.Context(), row, deviceLabel(row), "SW-SUL-01", "chefe")
		require.NoError(t, err)
		assert.Contains(t, msg, "dry-run")
		assert.Empty(t, f.calls, "nada sai de lugar nenhum com um dos modos em dry-run (%v)", modes)
		assert.False(t, f.rows[1].DeletedAt.Valid)
	}
}

func TestExclusaoQueFalhaTerminaNoCiclo(t *testing.T) {
	f := newFakeCascade()
	f.purgeErr = errors.New("librenms fora")
	c := f.cascader()
	row := *f.rows[1]
	msg, err := c.Delete(t.Context(), row, deviceLabel(row), "SW-SUL-01", "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "o próximo ciclo tenta de novo")
	assert.True(t, f.rows[1].DeletedAt.Valid, "o cadastro já está excluído")
	assert.NotContains(t, f.calls, "netbox.delete", "o NetBox espera as ferramentas")

	// Enquanto isso, o ciclo não o adota de volta.
	db := &fakeDB{portal: []store.PortalDevice{*f.rows[1]}}
	got, err := syncRegistry(t.Context(), db, &model.Intended{Devices: []model.Device{*f.nb[7]}}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Zero(t, got.adopted)

	f.purgeErr, f.calls = nil, nil
	c.Retry(t.Context())
	assert.Equal(t, []string{"tools.purge SW-SUL-01", "netbox.delete", "db.finish"}, f.calls)
	f.calls = nil
	c.Retry(t.Context())
	assert.Empty(t, f.calls, "terminada, nada a refazer (R3)")
}

func TestExclusaoDeCadastroAindaSemDevice(t *testing.T) {
	f := newFakeCascade()
	f.rows[1].NetboxID = nil
	row := *f.rows[1]
	msg, err := f.cascader().Delete(t.Context(), row, deviceLabel(row), "SW-SUL-01", "chefe")
	require.NoError(t, err)
	assert.Contains(t, msg, "ainda não estava no NetBox")
	assert.Equal(t, []string{"db.delete", "creds.remove"}, f.calls)
}
