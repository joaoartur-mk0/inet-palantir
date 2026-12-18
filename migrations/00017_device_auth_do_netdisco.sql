-- Bloco do Palantir no device_auth do deployment.yml do Netdisco (tarefa
-- M4.18, ADR 0011). Nenhuma community fica aqui: o valor só existe cifrado
-- em device_credentials e em texto puro no arquivo do Netdisco (exceção da
-- R10).
--
-- netdisco_auth_state é a linha única do estado da sincronização: o que o
-- job viu e fez por último. fingerprint resume o conjunto desejado (id, IP
-- e revisão da SNMP de cada device), sem segredo: igual ao último aplicado,
-- o job não abre SSH até a próxima conferência.
--
-- netdisco_auth_entries é o que está no arquivo, por cadastro: o IP e a
-- revisão da SNMP gravados e quando. A entrada vale para o Netdisco quando
-- o backend reiniciou depois de gravada (restarted_at >= written_at); só
-- então o discover do device é pedido.

-- +goose Up
CREATE TABLE netdisco_auth_state (
    id              boolean     PRIMARY KEY DEFAULT true CHECK (id),
    mode            text        NOT NULL,
    fingerprint     text        NOT NULL DEFAULT '',
    checked_at      timestamptz,
    written_at      timestamptz,
    restarted_at    timestamptz,
    restart_pending boolean     NOT NULL DEFAULT false,
    changes         text        NOT NULL DEFAULT '',
    error           text        NOT NULL DEFAULT '',
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE netdisco_auth_entries (
    device_id  bigint      PRIMARY KEY REFERENCES portal_devices (id) ON DELETE CASCADE,
    ip         inet        NOT NULL,
    revision   bigint      NOT NULL,
    written_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE netdisco_auth_entries;
DROP TABLE netdisco_auth_state;
