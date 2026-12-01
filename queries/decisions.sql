-- name: GetPendingItem :one
SELECT * FROM pending_items WHERE id = @id;

-- name: SetPendingException :execrows
-- Marca uma pendência aberta como exceção aceita. O reconcile não a fecha
-- nem a reabre (só itens open são fechados sozinhos).
UPDATE pending_items
SET status = 'exception', decided_by = @decided_by::text, decided_at = now()
WHERE id = @id AND status = 'open';

-- name: ReopenPendingItem :execrows
-- Volta uma exceção para aberta.
UPDATE pending_items
SET status = 'open', decided_by = @decided_by::text, decided_at = now()
WHERE id = @id AND status = 'exception';

-- name: MarkPendingApplied :execrows
-- Fecha uma pendência aprovada e gravada no NetBox.
UPDATE pending_items
SET status = 'applied', decided_by = @decided_by::text, decided_at = now()
WHERE id = @id AND status IN ('open', 'approved');

-- name: UpsertImportOverride :exec
-- Guarda o site ou a role escolhidos; o que não veio continua como estava.
INSERT INTO import_overrides (device, site, role, decided_by)
VALUES (@device, sqlc.narg(site), sqlc.narg(role), @decided_by)
ON CONFLICT (device) DO UPDATE SET
    site       = coalesce(EXCLUDED.site, import_overrides.site),
    role       = coalesce(EXCLUDED.role, import_overrides.role),
    decided_by = EXCLUDED.decided_by,
    decided_at = now();

-- name: ListImportOverrides :many
SELECT * FROM import_overrides ORDER BY device;
