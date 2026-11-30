-- Execuções da importação e suas divergências (ADR 0007, tarefa M4.6).
--
-- Cada palantir import, também em dry-run, grava uma linha em import_runs e
-- as linhas das planilhas em import_rows, com as mesmas colunas dos CSVs.
-- seq guarda a ordem de Result.Rows, para o CSV exportado do banco sair
-- igual ao gravado direto. A retenção apaga as execuções mais antigas
-- (import.retention_runs); as linhas vão junto (ON DELETE CASCADE).

-- +goose Up
CREATE TABLE import_runs (
    id             bigserial   PRIMARY KEY,
    started_at     timestamptz NOT NULL,
    finished_at    timestamptz NOT NULL DEFAULT now(),
    mode           text        NOT NULL,          -- dry-run, apply
    scope          text        NOT NULL,          -- all ou a lista do --device
    failed_sources text[]      NOT NULL DEFAULT '{}',
    summary        jsonb       NOT NULL DEFAULT '{}'
);

CREATE TABLE import_rows (
    run_id   bigint NOT NULL REFERENCES import_runs (id) ON DELETE CASCADE,
    seq      int    NOT NULL,
    sheet    text   NOT NULL,
    object   text   NOT NULL,
    field    text   NOT NULL,
    netbox   text   NOT NULL,
    netdisco text   NOT NULL,
    librenms text   NOT NULL,
    chosen   text   NOT NULL,
    rule     text   NOT NULL,
    action   text   NOT NULL,
    PRIMARY KEY (run_id, seq)
);
CREATE INDEX import_rows_sheet_idx ON import_rows (run_id, sheet, seq);
CREATE INDEX import_rows_object_idx ON import_rows (object);

-- +goose Down
DROP TABLE import_rows;
DROP TABLE import_runs;
