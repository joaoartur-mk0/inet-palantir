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
