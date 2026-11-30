-- Linhas repetidas do reconcile e retenção por gatilho (tarefa M4.1,
-- decisão de 2026-11-30).
--
-- O reconcile agendado roda a cada poucos minutos e quase sempre gera as
-- mesmas linhas. rows_hash identifica o conteúdo das linhas; uma execução
-- automática igual a uma anterior não grava as linhas de novo e aponta para
-- a que as tem (rows_from). A retenção passa a contar por gatilho e nunca
-- apaga uma execução de que outra ainda depende.

-- +goose Up
ALTER TABLE import_runs
    ADD COLUMN rows_hash text,
    ADD COLUMN rows_from bigint REFERENCES import_runs (id) ON DELETE SET NULL;
CREATE INDEX import_runs_hash_idx ON import_runs (rows_hash, id);

-- +goose Down
DROP INDEX import_runs_hash_idx;
ALTER TABLE import_runs DROP COLUMN rows_from, DROP COLUMN rows_hash;
