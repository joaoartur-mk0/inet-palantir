-- name: NetdiscoAuthDesired :many
-- Os devices que precisam de entrada no device_auth do Netdisco (ADR 0011):
-- do cadastro, ativos, com Monitorar e com credencial SNMP. O valor sai
-- cifrado; só quem tem a chave mestra o abre.
SELECT p.mgmt_ip, dc.*
FROM portal_devices p
JOIN device_credentials dc ON dc.device_id = p.id AND dc.kind = 'snmp'
WHERE p.deleted_at IS NULL AND p.retired_at IS NULL AND p.monitored
ORDER BY p.id;

-- name: GetNetdiscoAuthState :many
SELECT * FROM netdisco_auth_state;

-- name: SaveNetdiscoAuthState :exec
INSERT INTO netdisco_auth_state (id, mode, fingerprint, checked_at, written_at, restarted_at, restart_pending, changes, error, updated_at)
VALUES (true, @mode, @fingerprint, sqlc.narg(checked_at), sqlc.narg(written_at), sqlc.narg(restarted_at), @restart_pending, @changes, @error, now())
ON CONFLICT (id) DO UPDATE SET mode = EXCLUDED.mode, fingerprint = EXCLUDED.fingerprint, checked_at = EXCLUDED.checked_at,
    written_at = EXCLUDED.written_at, restarted_at = EXCLUDED.restarted_at, restart_pending = EXCLUDED.restart_pending,
    changes = EXCLUDED.changes, error = EXCLUDED.error, updated_at = now();

-- name: ListNetdiscoAuthEntries :many
SELECT * FROM netdisco_auth_entries ORDER BY device_id;

-- name: DeleteNetdiscoAuthEntries :exec
DELETE FROM netdisco_auth_entries;

-- name: InsertNetdiscoAuthEntry :exec
INSERT INTO netdisco_auth_entries (device_id, ip, revision, written_at) VALUES (@device_id, @ip, @revision, @written_at);

-- name: NetdiscoAuthReady :one
-- O discover do device do NetBox pode ser pedido (ADR 0011): ele não tem
-- cadastro ativo com SNMP de community (nada a esperar: a v3 não vai ao
-- bloco), ou a entrada dele está no arquivo com o IP e a revisão atuais e o
-- backend reiniciou depois.
SELECT (NOT EXISTS (
        SELECT 1 FROM portal_devices p
        JOIN device_credentials dc ON dc.device_id = p.id AND dc.kind = 'snmp'
            AND lower(coalesce(dc.version, '')) IN ('', 'v1', 'v2c')
        WHERE p.netbox_id = @netbox_id::integer AND p.deleted_at IS NULL AND p.retired_at IS NULL AND p.monitored)
    OR EXISTS (
        SELECT 1 FROM portal_devices p
        JOIN device_credentials dc ON dc.device_id = p.id AND dc.kind = 'snmp'
        JOIN netdisco_auth_entries e ON e.device_id = p.id AND e.ip = p.mgmt_ip AND e.revision = dc.revision
        JOIN netdisco_auth_state s ON s.restarted_at >= e.written_at
        WHERE p.netbox_id = @netbox_id::integer AND p.deleted_at IS NULL AND p.retired_at IS NULL)
)::boolean AS ready;
