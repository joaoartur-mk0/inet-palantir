-- Consultas do resumo diário (tarefa M4.5). Só leitura.

-- name: SummaryNewPendingByKind :many
-- Pendências abertas pela primeira vez desde @since, por tipo.
SELECT kind, count(*)::int AS total
FROM pending_items
WHERE first_seen >= @since
GROUP BY kind
ORDER BY total DESC, kind;

-- name: SummaryNewPendingSamples :many
-- Até @per_kind exemplos de cada tipo, os mais recentes: um tipo com muitos
-- itens não tira os exemplos dos outros.
SELECT kind, object_key
FROM (
    SELECT kind, object_key, first_seen, id,
           row_number() OVER (PARTITION BY kind ORDER BY first_seen DESC, id DESC) AS n
    FROM pending_items
    WHERE first_seen >= @since
) s
WHERE n <= @per_kind::int
ORDER BY kind, first_seen DESC, id DESC;

-- name: SummaryDecisions :many
-- Decisões desde @since: as de pessoas (exceção, aprovação, reabertura) e
-- as fechadas sozinhas pelo Palantir (decided_by = 'palantir').
SELECT status, coalesce(decided_by, '')::text AS decided_by, count(*)::int AS total
FROM pending_items
WHERE decided_at >= @since
GROUP BY status, decided_by
ORDER BY status, decided_by;

-- name: SummaryOpenPending :one
SELECT count(*)::int FROM pending_items WHERE status = 'open';

-- name: SummaryOpenFindingsByKind :many
SELECT kind, count(*)::int AS total
FROM findings
WHERE resolved_at IS NULL
GROUP BY kind
ORDER BY total DESC, kind;

-- name: SummaryProvisioning :many
-- Ações de provisionamento desde @since (sem os marcos de saída, target
-- netbox), por ferramenta, ação, modo e resultado.
SELECT target, action, mode, result, count(*)::int AS total
FROM provisioning_log
WHERE created_at >= @since AND target <> 'netbox'
GROUP BY target, action, mode, result
ORDER BY target, action, mode, result;

-- name: SummaryRuns :many
-- Execuções do ciclo de importação desde @since, por gatilho e modo, com
-- a soma das mudanças do resumo de cada uma.
SELECT trigger, mode, count(*)::int AS runs,
       coalesce(sum((summary->>'mudancas')::int), 0)::int AS changes,
       coalesce(sum((summary->>'gravadas')::int), 0)::int AS applied,
       coalesce(sum((summary->>'nao_gravadas')::int), 0)::int AS failed
FROM import_runs
WHERE started_at >= @since
GROUP BY trigger, mode
ORDER BY trigger, mode;
