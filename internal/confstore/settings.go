// Package confstore guarda no PostgreSQL as configurações sem segredo e os
// segredos cifrados do Palantir, com config_storage: database (tarefa
// M4.10, ADR 0009). O config.yaml continua com o necessário para subir.
package confstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// SeedUser é o autor das linhas semeadas a partir dos arquivos.
const SeedUser = "semeadura"

// LoadSettings aplica a cfg os grupos de configuração do banco. Antes,
// semeia os grupos que o config.yaml define (fileKeys) e o banco ainda não
// tem: na primeira subida com config_storage: database, nada muda de
// comportamento. Depois disso vale o banco; um grupo do arquivo diferente do
// banco é ignorado com aviso no log. Não valida: chame cfg.Validate depois.
func LoadSettings(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config, fileKeys []string, log *slog.Logger) error {
	fileText := map[string]string{}
	for _, k := range fileKeys {
		text, err := cfg.SettingYAML(k)
		if err != nil {
			return err
		}
		fileText[k] = text
	}
	if err := seedSettings(ctx, pool, fileKeys, fileText); err != nil {
		return err
	}
	rows, err := store.New(pool).ListSettings(ctx)
	if err != nil {
		return fmt.Errorf("ler configurações do banco: %w", err)
	}
	for _, r := range rows {
		if !config.IsSettingKey(r.Key) {
			log.WarnContext(ctx, "configuração do banco desconhecida ignorada", "chave", r.Key)
			continue
		}
		if err := cfg.ApplySetting(r.Key, r.Value); err != nil {
			return fmt.Errorf("configuração do banco: %w", err)
		}
		if t, ok := fileText[r.Key]; ok && t != r.Value {
			log.WarnContext(ctx, "grupo do config.yaml ignorado: vale o do banco (mude pela gerência do portal)", "chave", r.Key, "por", r.UpdatedBy)
		}
	}
	return nil
}

// seedSettings grava os grupos do arquivo que faltam no banco, com o
// histórico, numa transação: ON CONFLICT DO NOTHING torna a semeadura
// idempotente e segura com duas subidas ao mesmo tempo (R3).
func seedSettings(ctx context.Context, pool *pgxpool.Pool, keys []string, text map[string]string) error {
	if len(keys) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		for _, k := range keys {
			n, err := q.SeedSetting(ctx, store.SeedSettingParams{Key: k, Value: text[k], UserName: SeedUser})
			if err != nil {
				return fmt.Errorf("semear configuração %s: %w", k, err)
			}
			if n == 0 {
				continue
			}
			if err := q.InsertSettingHistory(ctx, store.InsertSettingHistoryParams{Key: k, Value: text[k], UserName: SeedUser}); err != nil {
				return fmt.Errorf("histórico da configuração %s: %w", k, err)
			}
		}
		return nil
	})
}

// ErrInvalid marca um valor recusado pela validação: a mensagem pode ir ao
// usuário.
var ErrInvalid = errors.New("configuração inválida")

// SaveSetting troca o grupo key pelo trecho YAML text, gravado por user.
// Valida a configuração inteira com o grupo novo (base é a vigente) e grava
// o grupo na forma canônica, com o histórico, numa transação. Devolve a
// configuração resultante.
func SaveSetting(ctx context.Context, pool *pgxpool.Pool, base *config.Config, key, text, user string) (*config.Config, error) {
	if !config.IsSettingKey(key) {
		return nil, fmt.Errorf("%w: grupo %q não fica no banco (use um de: %v)", ErrInvalid, key, config.SettingKeys())
	}
	next := *base
	if err := next.ApplySetting(key, text); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := next.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	canonical, err := next.SettingYAML(key)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: key, Value: canonical, UserName: user}); err != nil {
			return fmt.Errorf("gravar configuração %s: %w", key, err)
		}
		if err := q.InsertSettingHistory(ctx, store.InsertSettingHistoryParams{Key: key, Value: canonical, UserName: user}); err != nil {
			return fmt.Errorf("histórico da configuração %s: %w", key, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &next, nil
}

// History devolve as últimas trocas de configuração.
func History(ctx context.Context, q *store.Queries, limit int32) ([]store.SettingsHistory, error) {
	rows, err := q.ListSettingHistory(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("histórico das configurações: %w", err)
	}
	return slices.Clip(rows), nil
}
