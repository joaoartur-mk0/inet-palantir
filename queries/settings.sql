-- name: ListSettings :many
-- Os grupos de configuração gravados no banco (M4.10).
SELECT * FROM settings ORDER BY key;

-- name: SeedSetting :execrows
-- Semeia um grupo a partir do config.yaml; nunca sobrescreve o do banco.
INSERT INTO settings (key, value, updated_by) VALUES (@key, @value, @user_name)
ON CONFLICT (key) DO NOTHING;

-- name: UpsertSetting :exec
INSERT INTO settings (key, value, updated_by) VALUES (@key, @value, @user_name)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now();

-- name: InsertSettingHistory :exec
INSERT INTO settings_history (key, value, changed_by) VALUES (@key, @value, @user_name);

-- name: ListSettingHistory :many
-- As últimas trocas de configuração, mais recentes primeiro.
SELECT * FROM settings_history ORDER BY changed_at DESC, id DESC LIMIT @max_rows;
