-- Tabela de controle do goose, criada pelo próprio goose (palantir migrate).
-- Declarada aqui só para o sqlc tipar queries/schema_status.sql. Se uma
-- atualização do goose mudar este layout, os testes de internal/store falham.
CREATE TABLE goose_db_version (
    id         serial    PRIMARY KEY,
    version_id bigint    NOT NULL,
    is_applied boolean   NOT NULL,
    tstamp     timestamp NOT NULL DEFAULT now()
);
