-- name: UpsertPendingItem :exec
-- Registra o que a importação não resolveu sozinha (ADR 0006). Idempotente
-- (R3): um item aberto com a mesma chave só atualiza last_seen e o valor
-- observado; um item já resolvido vira histórico e o novo abre outra linha
-- (migração 00002).
INSERT INTO pending_items (kind, object_key, observed_value, source)
VALUES (@kind, @object_key, @observed_value, @source)
ON CONFLICT (kind, object_key) WHERE status NOT IN ('resolved', 'applied') DO UPDATE SET
    observed_value = EXCLUDED.observed_value,
    last_seen      = now();

-- name: ResolveStalePendingItems :execrows
-- Fecha os itens abertos da importação que não apareceram nesta execução:
-- foram resolvidos (regra corrigida, device com IP...). Só itens com kind
-- começando por @kind_prefix e sem decisão humana (status open).
UPDATE pending_items
SET status = 'resolved', decided_by = 'palantir', decided_at = now()
WHERE status = 'open'
  AND starts_with(kind, @kind_prefix::text)
  AND NOT ((kind || '|' || object_key) = ANY (@seen::text[]));

-- name: UpsertFinding :exec
-- Registra uma inconsistência técnica, como collect_failed (R11).
INSERT INTO findings (kind, severity, object_key, detail)
VALUES (@kind, @severity, @object_key, @detail)
ON CONFLICT (kind, object_key) WHERE resolved_at IS NULL DO UPDATE SET
    severity  = EXCLUDED.severity,
    detail    = EXCLUDED.detail,
    last_seen = now();

-- name: ResolveStaleFindings :execrows
-- Fecha os findings abertos de @kind, abertos pelo fluxo @origin
-- (detail->>'origem'), que não apareceram nesta execução. Findings de
-- outros fluxos ficam como estão.
UPDATE findings
SET resolved_at = now()
WHERE resolved_at IS NULL
  AND kind = @kind
  AND detail->>'origem' = @origin::text
  AND NOT (object_key = ANY (@seen::text[]));

-- name: InsertImportRun :one
-- Uma execução do palantir import (ADR 0007), gravada ao fim, também em
-- dry-run: o banco do Palantir não é gravação externa (R2).
INSERT INTO import_runs (started_at, mode, scope, failed_sources, summary, trigger)
VALUES (@started_at, @mode, @scope, @failed_sources, @summary, @trigger)
RETURNING id;

-- name: InsertImportRows :copyfrom
-- As linhas das planilhas da execução, em lote (COPY).
INSERT INTO import_rows (run_id, seq, sheet, object, field, netbox, netdisco, librenms, chosen, rule, action)
VALUES (@run_id, @seq, @sheet, @object, @field, @netbox, @netdisco, @librenms, @chosen, @rule, @action);

-- name: GetImportRun :one
SELECT * FROM import_runs WHERE id = @id;

-- name: ListImportRuns :many
-- As execuções mais recentes primeiro.
SELECT * FROM import_runs ORDER BY id DESC LIMIT @max_runs;

-- name: ListImportRows :many
-- As linhas de uma execução, na ordem em que foram geradas.
SELECT * FROM import_rows WHERE run_id = @run_id ORDER BY seq;

-- name: DeleteOldImportRuns :execrows
-- Retenção: fica com as @keep execuções mais recentes; as linhas vão junto.
DELETE FROM import_runs
WHERE id NOT IN (SELECT id FROM import_runs ORDER BY id DESC LIMIT @keep);
