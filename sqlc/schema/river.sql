-- Tabela de controle do River, criada pelo próprio River (palantir migrate).
-- Declarada aqui só para o sqlc tipar queries/schema_status.sql. Se uma
-- atualização do River mudar este layout, os testes de internal/store falham.
CREATE TABLE river_migration (
    line       text        NOT NULL,
    version    bigint      NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (line, version)
);

-- Fila do River, só as colunas que o portal lê (queries/portal.sql). state é
-- um enum no River; as consultas o leem como text.
CREATE TABLE river_job (
    id           bigint      PRIMARY KEY,
    kind         text        NOT NULL,
    state        text        NOT NULL,
    args         jsonb       NOT NULL,
    errors       jsonb[],
    attempted_at timestamptz,
    finalized_at timestamptz,
    scheduled_at timestamptz NOT NULL,
    created_at   timestamptz NOT NULL
);
