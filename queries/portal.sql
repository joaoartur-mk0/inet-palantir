-- name: LatestJobs :many
-- O job mais recente de cada tipo, para a página inicial e o /api/v1/status.
SELECT DISTINCT ON (kind)
       kind, state::text AS state, attempted_at, finalized_at, scheduled_at,
       coalesce(errors[array_length(errors, 1)]->>'error', '')::text AS last_error
FROM river_job
ORDER BY kind, id DESC;

-- name: ListPendingItems :many
-- Pendências por status (vazio: todas), as vistas mais recentemente primeiro.
SELECT * FROM pending_items
WHERE (@status::text = '' OR status = @status::text)
ORDER BY last_seen DESC, id DESC
LIMIT @max_items;

-- name: ListOpenFindings :many
-- Os mais graves primeiro: os findings de VLAN, regravados a cada ciclo, não
-- empurram um collect_failed para fora do limite.
SELECT * FROM findings WHERE resolved_at IS NULL
ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END, kind, last_seen DESC, id DESC
LIMIT @max_items;

-- name: SearchImportRows :many
-- Linhas de uma execução, filtradas por planilha (vazio: todas), por ação
-- (vazio: todas) e por objeto (trecho, sem diferenciar caixa).
SELECT * FROM import_rows
WHERE run_id = @run_id
  AND (@sheet::text = '' OR sheet = @sheet::text)
  AND (@action::text = '' OR action = @action::text)
  AND (@object::text = '' OR object ILIKE '%' || @object::text || '%')
ORDER BY seq
LIMIT @max_rows OFFSET @skip;

-- name: DeviceImportRows :many
-- Linhas de um device numa execução: o próprio device (objeto igual à
-- chave) e os objetos dele (chave seguida de "|", como interfaces).
SELECT * FROM import_rows
WHERE run_id = @run_id
  AND (object = @device::text OR starts_with(object, @device::text || '|'))
ORDER BY seq
LIMIT @max_rows;

-- name: DeviceIDMapsByName :many
-- Vínculos de devices cujo nome (chave canônica) contém o trecho.
SELECT * FROM id_map WHERE kind = 'device' AND canonical_key ILIKE '%' || @name::text || '%' ORDER BY canonical_key LIMIT 50;

-- name: ProvisioningLogByDevice :many
SELECT * FROM provisioning_log WHERE netbox_id = @netbox_id ORDER BY id DESC LIMIT @max_items;

-- name: PendingItemsByObject :many
-- Pendências e findings de um objeto (chave exata ou netbox-device:<id>).
SELECT * FROM pending_items WHERE object_key = ANY (@keys::text[]) ORDER BY last_seen DESC LIMIT 50;
