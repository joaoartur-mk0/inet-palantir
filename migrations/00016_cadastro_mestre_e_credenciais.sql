-- Cadastro do Palantir como fonte e credenciais por device (tarefa M4.13,
-- ADR 0010, R0 e R10).
--
-- origin diz de onde o device entrou no cadastro: pelo portal, adotado do
-- NetBox ou aprovado da fila de descobertos. deleted_at marca a exclusão
-- pelo portal (a linha fica para auditoria e para o ciclo saber que a
-- ausência nas ferramentas é intencional).
--
-- As credenciais deixam de ser perfis compartilhados: cada device tem as
-- suas, uma linha por tipo (snmp, ssh, telnet, routeros), com o valor YAML
-- cifrado em AES-256-GCM pela chave mestra (fora do banco). O dado
-- autenticado da cifra é "device:<id>:<tipo>": um valor copiado para outro
-- device ou outro tipo não abre. username e version ficam em claro só para
-- o portal mostrar o que está cadastrado sem decifrar nada.
--
-- revision sobe só quando o valor muda de fato (não na rotação da chave
-- mestra); librenms_revision é a revisão da SNMP com que o device está
-- cadastrado no LibreNMS. Revisão nova com o device já no LibreNMS faz o
-- Palantir removê-lo e cadastrá-lo de novo com a credencial nova (a API
-- documentada não troca a community de um device existente).

-- +goose Up
ALTER TABLE portal_devices
    ADD COLUMN origin text NOT NULL DEFAULT 'portal'
        CHECK (origin IN ('portal', 'netbox', 'descoberto')),
    ADD COLUMN deleted_by text,
    ADD COLUMN deleted_at timestamptz,
    -- owned_at: desde quando os campos do portal deste cadastro valem sobre
    -- o NetBox (ADR 0010). NULL é um cadastro ligado que ainda não tomou os
    -- valores do NetBox como ponto de partida.
    ADD COLUMN owned_at timestamptz,
    ALTER COLUMN credential_profile DROP NOT NULL;

-- O IP de um cadastro excluído pelo portal fica livre para outro cadastro.
DROP INDEX portal_devices_ip_ativo;
CREATE UNIQUE INDEX portal_devices_ip_ativo ON portal_devices (mgmt_ip) WHERE retired_at IS NULL AND deleted_at IS NULL;

CREATE TABLE device_credentials (
    device_id  bigint      NOT NULL REFERENCES portal_devices (id) ON DELETE CASCADE,
    kind       text        NOT NULL CHECK (kind IN ('snmp', 'ssh', 'telnet', 'routeros')),
    username   text,
    version    text,
    key_id     text        NOT NULL,
    nonce      bytea       NOT NULL,
    ciphertext bytea       NOT NULL,
    revision   bigint      NOT NULL DEFAULT 1,
    librenms_revision bigint,
    updated_by text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, kind)
);

-- +goose Down
DROP TABLE device_credentials;
DROP INDEX portal_devices_ip_ativo;
DELETE FROM portal_devices WHERE deleted_at IS NOT NULL;
CREATE UNIQUE INDEX portal_devices_ip_ativo ON portal_devices (mgmt_ip) WHERE retired_at IS NULL;
UPDATE portal_devices SET credential_profile = '' WHERE credential_profile IS NULL;
ALTER TABLE portal_devices
    ALTER COLUMN credential_profile SET NOT NULL,
    DROP COLUMN owned_at,
    DROP COLUMN deleted_at,
    DROP COLUMN deleted_by,
    DROP COLUMN origin;
