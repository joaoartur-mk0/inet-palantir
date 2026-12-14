-- Configurações no banco (tarefa M4.10, ADR 0009).
--
-- Com config_storage: database, os grupos de configuração sem segredo
-- (modes, schedules, concurrency, provision, reconcile, import, vlanpath e
-- telegram) valem daqui, e não do config.yaml. Cada linha guarda o grupo
-- inteiro como um trecho YAML, validado pelo mesmo carregador do arquivo.
-- Segredos nunca entram nesta tabela (R10): ficam cifrados em secrets.

-- +goose Up
CREATE TABLE settings (
    key        text        PRIMARY KEY,
    value      text        NOT NULL,          -- trecho YAML do grupo
    updated_by text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Toda troca fica registrada: quem, quando e o valor gravado.
CREATE TABLE settings_history (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    key        text        NOT NULL,
    value      text        NOT NULL,
    changed_by text        NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX settings_history_key ON settings_history (key, changed_at DESC);

-- +goose Down
DROP TABLE settings_history;
DROP TABLE settings;
