-- Esquema inicial do Palantir (docs/desenvolvimento.md, seção 5).
-- As tabelas do River são criadas pelo próprio River (palantir migrate).

-- +goose Up

-- Fotografia de cada ciclo de observação (uma linha por fonte por ciclo).
CREATE TABLE observed_snapshots (
    id           bigserial   PRIMARY KEY,
    source       text        NOT NULL,          -- netdisco, librenms, collector:routeros...
    taken_at     timestamptz NOT NULL DEFAULT now(),
    payload      jsonb       NOT NULL,          -- model.Observation serializada
    device_count int         NOT NULL,
    error        text
);
CREATE INDEX observed_snapshots_source_taken_at_idx ON observed_snapshots (source, taken_at DESC);

-- Mesmo objeto nas três ferramentas.
CREATE TABLE id_map (
    id             bigserial   PRIMARY KEY,
    kind           text        NOT NULL,        -- device, interface
    canonical_key  text        NOT NULL,        -- ex.: RB-CENTRO-01 ou RB-CENTRO-01|sfp-sfpplus1
    netbox_id      int,
    librenms_id    int,
    netdisco_key   text,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, canonical_key)
);

-- Pendências da reconciliação (decisão humana).
CREATE TABLE pending_items (
    id             bigserial   PRIMARY KEY,
    kind           text        NOT NULL,        -- device_not_in_netbox, cable_missing, vlan_mismatch...
    object_key     text        NOT NULL,
    netbox_value   jsonb,
    observed_value jsonb,
    suggested      jsonb,                       -- o que será gravado se aprovado
    source         text        NOT NULL,
    status         text        NOT NULL DEFAULT 'open', -- open, approved, applied, exception, resolved
    first_seen     timestamptz NOT NULL DEFAULT now(),
    last_seen      timestamptz NOT NULL DEFAULT now(),
    decided_by     text,
    decided_at     timestamptz,
    UNIQUE (kind, object_key)
);
CREATE INDEX pending_items_status_idx ON pending_items (status);

-- Caminhos de VLAN calculados.
CREATE TABLE vlan_paths (
    vlan_id      int         NOT NULL,
    vlan_group   text        NOT NULL DEFAULT 'global',
    status       text        NOT NULL,          -- complete, partial, broken, no_origin, multi_origin
    hops         jsonb       NOT NULL,          -- [{device, in_if, out_if, tagged}]
    computed_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (vlan_group, vlan_id)
);

-- Cada ação de provisionamento.
CREATE TABLE provisioning_log (
    id           bigserial   PRIMARY KEY,
    netbox_id    int         NOT NULL,
    target       text        NOT NULL,          -- librenms, netdisco
    action       text        NOT NULL,          -- ensure, disable, remove, manual_link
    mode         text        NOT NULL,          -- dry-run, apply
    result       text        NOT NULL,          -- ok, error, skipped
    detail       jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Inconsistências técnicas (seção 6.4 da concepção).
CREATE TABLE findings (
    id           bigserial   PRIMARY KEY,
    kind         text        NOT NULL,
    severity     text        NOT NULL,          -- info, warning, critical
    object_key   text        NOT NULL,
    detail       jsonb,
    first_seen   timestamptz NOT NULL DEFAULT now(),
    last_seen    timestamptz NOT NULL DEFAULT now(),
    resolved_at  timestamptz,
    UNIQUE (kind, object_key)
);

-- Webhooks recebidos (deduplicação e auditoria).
CREATE TABLE webhook_events (
    request_id   text        PRIMARY KEY,       -- request_id do payload do NetBox
    received_at  timestamptz NOT NULL DEFAULT now(),
    model        text        NOT NULL,
    event        text        NOT NULL,
    object_id    int         NOT NULL,
    username     text        NOT NULL,
    ignored      boolean     NOT NULL DEFAULT false -- true quando o autor é o próprio Palantir
);

-- +goose Down
DROP TABLE webhook_events;
DROP TABLE findings;
DROP TABLE provisioning_log;
DROP TABLE vlan_paths;
DROP TABLE pending_items;
DROP TABLE id_map;
DROP TABLE observed_snapshots;
