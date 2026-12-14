package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// dbSettings é a edição das configurações pelo portal, com
// config_storage: database (M4.10): grava pelo confstore e troca a
// configuração vigente do serve, que vale no ciclo seguinte.
type dbSettings struct {
	pool *pgxpool.Pool
	live *liveConfig
	sec  confstore.Secrets
}

var _ portal.SettingsStore = dbSettings{}

func (s dbSettings) Settings(ctx context.Context) ([]portal.Setting, error) {
	rows, err := store.New(s.pool).ListSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("ler configurações do banco: %w", err)
	}
	out := make([]portal.Setting, 0, len(rows))
	for _, r := range rows {
		if !config.IsSettingKey(r.Key) {
			continue
		}
		out = append(out, portal.Setting{Key: r.Key, Value: r.Value, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt.Time, Restart: portal.RestartNote(r.Key)})
	}
	return out, nil
}

func (s dbSettings) Save(ctx context.Context, key, value, user string) error {
	base := s.live.Refresh(ctx)
	next, err := confstore.SaveSetting(ctx, s.pool, base, key, value, user)
	if errors.Is(err, confstore.ErrInvalid) {
		return fmt.Errorf("%w: %w", portal.ErrSettingInvalid, err)
	}
	if err != nil {
		return err
	}
	s.live.Set(next)
	return nil
}

func (s dbSettings) SettingHistory(ctx context.Context, limit int) ([]portal.SettingChange, error) {
	rows, err := confstore.History(ctx, store.New(s.pool), clampLimit(limit))
	if err != nil {
		return nil, err
	}
	out := make([]portal.SettingChange, len(rows))
	for i, r := range rows {
		out[i] = portal.SettingChange{Key: r.Key, Value: r.Value, ChangedBy: r.ChangedBy, ChangedAt: r.ChangedAt.Time}
	}
	return out, nil
}

func (s dbSettings) SecretHistory(ctx context.Context, limit int) ([]portal.SecretChange, error) {
	rows, err := s.sec.History(ctx, clampLimit(limit))
	if err != nil {
		return nil, err
	}
	out := make([]portal.SecretChange, len(rows))
	for i, r := range rows {
		out[i] = portal.SecretChange{Name: r.Name, Action: r.Action, ChangedBy: r.ChangedBy, ChangedAt: r.ChangedAt.Time}
	}
	return out, nil
}

// clampLimit leva o limite do portal ao int32 da consulta.
func clampLimit(n int) int32 {
	return int32(min(max(n, 1), 1000)) // #nosec G115 -- limitado a 1..1000
}
