-- Índice de provisioning_log por device (0.4, decisão de 2026-11-25).
--
-- Cada provision_device e remove_device consulta o último marco de saída e
-- os discovers do device (queries/provision.sql); a tabela só cresce, com
-- uma linha por ação, também em dry-run.

-- +goose Up
CREATE INDEX provisioning_log_device_idx ON provisioning_log (netbox_id, target, id);

-- +goose Down
DROP INDEX provisioning_log_device_idx;
