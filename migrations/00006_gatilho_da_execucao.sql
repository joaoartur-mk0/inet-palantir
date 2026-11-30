-- O que disparou cada execução da importação (tarefa M4.1, decisão de
-- 2026-11-30): o palantir import, o reconcile agendado, o reconcile depois
-- de um evento do NetBox ou o palantir reconcile manual. As execuções
-- anteriores eram todas do palantir import.

-- +goose Up
ALTER TABLE import_runs ADD COLUMN trigger text NOT NULL DEFAULT 'import';

-- +goose Down
ALTER TABLE import_runs DROP COLUMN trigger;
