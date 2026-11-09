-- Tabela de controle do River, criada pelo próprio River (palantir migrate).
-- Declarada aqui só para o sqlc tipar queries/schema_status.sql. Se uma
-- atualização do River mudar este layout, os testes de internal/store falham.
CREATE TABLE river_migration (
    line       text        NOT NULL,
    version    bigint      NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (line, version)
);
