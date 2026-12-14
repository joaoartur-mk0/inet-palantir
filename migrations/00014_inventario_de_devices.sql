-- Inventário de estado do provisionamento (tarefa M4.11).
--
-- Uma linha por device do NetBox, com o que o Palantir sabe dele nas
-- ferramentas: se está no LibreNMS e no Netdisco, por que não está e
-- quando tenta de novo. O NetBox continua a fonte da verdade (o cadastro);
-- esta tabela é derivada e recalculada a cada provision_device e a cada
-- ciclo completo. Nunca é usada para decidir o que gravar no NetBox.
--
-- state:
--   provisionado    no LibreNMS (ativo) e no Netdisco
--   aguardando      cadastro ou descoberta pedidos; falta confirmar
--   dry_run         pronto, mas modes.provision está em dry-run
--   falhou          a última tentativa deu erro numa ferramenta
--   bloqueado       falta pré-requisito (R7) ou a ferramenta recusou
--   nao_monitorado  sem a tag monitorar (escolha do cadastro)
--   inativo         status do NetBox fora de active e decommissioning
--   saindo          decommissioning: desativado, remoção após a carência (R8)
--   excluido        excluído do NetBox

-- +goose Up
CREATE TABLE device_inventory (
    netbox_id       integer     PRIMARY KEY,
    name            text        NOT NULL,
    primary_ip      inet,
    platform        text        NOT NULL DEFAULT '',
    netbox_status   text        NOT NULL DEFAULT '',
    monitored       boolean     NOT NULL DEFAULT false,
    state           text        NOT NULL,
    reasons         text[]      NOT NULL DEFAULT '{}',
    librenms        text        NOT NULL DEFAULT '',
    librenms_id     integer,
    netdisco_known  boolean     NOT NULL DEFAULT false,
    netdisco_job    text        NOT NULL DEFAULT '',
    mode            text        NOT NULL DEFAULT '',
    attempts        integer     NOT NULL DEFAULT 0,
    last_attempt_at timestamptz,
    next_attempt_at timestamptz,
    state_since     timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT device_inventory_state_check CHECK (state IN ('provisionado', 'aguardando', 'dry_run', 'falhou',
        'bloqueado', 'nao_monitorado', 'inativo', 'saindo', 'excluido'))
);

CREATE INDEX device_inventory_state_idx ON device_inventory (state);
CREATE INDEX device_inventory_next_attempt_idx ON device_inventory (next_attempt_at) WHERE next_attempt_at IS NOT NULL;

-- +goose Down
DROP TABLE device_inventory;
