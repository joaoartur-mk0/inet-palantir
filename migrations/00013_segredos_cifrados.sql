-- Segredos cifrados no banco (tarefa M4.10, ADR 0009, R10).
--
-- Com config_storage: database, cada chave de primeiro nível do antigo
-- secrets.yaml (netbox_token, credential_profiles, portal_users...) vira uma
-- linha, com o valor YAML cifrado em AES-256-GCM. A chave mestra fica fora
-- do banco (/etc/inet-palantir/master.key); key_id identifica qual chave
-- cifrou a linha, sem revelá-la. O nome da linha é o dado autenticado da
-- cifra: um valor copiado para outra linha não abre.

-- +goose Up
CREATE TABLE secrets (
    name       text        PRIMARY KEY,
    key_id     text        NOT NULL,
    nonce      bytea       NOT NULL,
    ciphertext bytea       NOT NULL,
    updated_by text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Quem mudou o quê e quando; nunca o valor, nem cifrado.
CREATE TABLE secrets_history (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text        NOT NULL,
    action     text        NOT NULL,          -- set, remove, rotate
    key_id     text        NOT NULL,
    changed_by text        NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX secrets_history_changed ON secrets_history (changed_at DESC);

-- +goose Down
DROP TABLE secrets_history;
DROP TABLE secrets;
