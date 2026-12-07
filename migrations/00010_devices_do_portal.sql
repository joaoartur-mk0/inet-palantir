-- Devices cadastrados pelo portal (tarefa M4.8).
--
-- O approver informa o IP de gerência e um perfil de credencial; o resto é
-- opcional. Cada linha é entregue ao ciclo de importação e reconcile como
-- um device observado pela fonte "portal": as regras, as pendências, a R5
-- e o Mode da importação valem igual. O observado vence (ADR 0006): o que
-- o Netdisco e o LibreNMS informam prevalece sobre o formulário. Retirar
-- marca retired_at; a linha fica para auditoria (R4).

-- +goose Up
CREATE TABLE portal_devices (
    id                 bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mgmt_ip            inet        NOT NULL,
    name               text,
    platform           text,
    model              text,
    site               text,        -- slug escolhido no formulário
    role               text,        -- slug escolhido no formulário
    credential_profile text        NOT NULL,
    description        text,
    netbox_id          integer,     -- device criado no NetBox
    created_by         text        NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_by         text        NOT NULL,
    updated_at         timestamptz NOT NULL DEFAULT now(),
    retired_by         text,
    retired_at         timestamptz
);

-- Um IP só pode estar em um cadastro ativo; o retirado pode ser recadastrado.
CREATE UNIQUE INDEX portal_devices_ip_ativo ON portal_devices (mgmt_ip) WHERE retired_at IS NULL;

-- +goose Down
DROP TABLE portal_devices;
