-- name: SaveDeviceInventory :one
-- Grava o estado do device calculado por um provision_device. Devolve o
-- estado anterior ('' se o device é novo no inventário), para avisar só
-- na troca. attempts conta as tentativas seguidas sem chegar a
-- provisionado (também as bloqueadas por uma ferramenta, que voltam no
-- provision_retry com o mesmo intervalo crescente); a próxima tentativa (next_attempt_at) é agendada depois,
-- por SetInventoryRetry.
WITH old AS (
    SELECT state FROM device_inventory WHERE netbox_id = @netbox_id
)
INSERT INTO device_inventory AS d (netbox_id, name, primary_ip, platform, netbox_status, monitored, state, reasons,
    librenms, librenms_id, netdisco_known, netdisco_job, mode, attempts, last_attempt_at, state_since, updated_at)
VALUES (@netbox_id, @name, sqlc.narg('primary_ip'), @platform, @netbox_status, @monitored, @state, @reasons::text[],
    @librenms, sqlc.narg('librenms_id'), @netdisco_known, @netdisco_job, @mode,
    CASE WHEN @attempted::boolean THEN 1 ELSE 0 END,
    CASE WHEN @attempted::boolean THEN now() END, now(), now())
ON CONFLICT (netbox_id) DO UPDATE SET
    name = EXCLUDED.name,
    primary_ip = EXCLUDED.primary_ip,
    platform = EXCLUDED.platform,
    netbox_status = EXCLUDED.netbox_status,
    monitored = EXCLUDED.monitored,
    state = EXCLUDED.state,
    reasons = EXCLUDED.reasons,
    librenms = EXCLUDED.librenms,
    librenms_id = coalesce(EXCLUDED.librenms_id, d.librenms_id),
    netdisco_known = EXCLUDED.netdisco_known,
    netdisco_job = EXCLUDED.netdisco_job,
    mode = EXCLUDED.mode,
    attempts = CASE WHEN EXCLUDED.state IN ('aguardando', 'falhou', 'bloqueado') AND @attempted::boolean THEN d.attempts + 1
                    WHEN EXCLUDED.state IN ('aguardando', 'falhou', 'bloqueado') THEN d.attempts
                    ELSE 0 END,
    last_attempt_at = CASE WHEN @attempted::boolean THEN now() ELSE d.last_attempt_at END,
    next_attempt_at = NULL,
    state_since = CASE WHEN d.state = EXCLUDED.state THEN d.state_since ELSE now() END,
    updated_at = now()
RETURNING coalesce((SELECT state FROM old), '')::text AS previous_state, d.attempts;

-- name: ObserveDeviceInventory :exec
-- Estado visto pela varredura do ciclo completo (sem tentativa): só
-- grava os devices novos no inventário e, com @overwrite, a situação que
-- a varredura conhece sozinha (nas duas ferramentas, fora de active, sem
-- os pré-requisitos). Um device que falta numa ferramenta (sem @overwrite)
-- fica com o estado e os motivos do último provision_device, a menos que
-- ele dissesse o contrário (provisionado, inativo...).
INSERT INTO device_inventory AS d (netbox_id, name, primary_ip, platform, netbox_status, monitored, state, reasons,
    librenms, librenms_id, netdisco_known)
VALUES (@netbox_id, @name, sqlc.narg('primary_ip'), @platform, @netbox_status, @monitored, @state, @reasons::text[],
    @librenms, sqlc.narg('librenms_id'), @netdisco_known)
ON CONFLICT (netbox_id) DO UPDATE SET
    name = EXCLUDED.name,
    primary_ip = EXCLUDED.primary_ip,
    platform = EXCLUDED.platform,
    netbox_status = EXCLUDED.netbox_status,
    monitored = EXCLUDED.monitored,
    state = EXCLUDED.state,
    reasons = EXCLUDED.reasons,
    librenms = EXCLUDED.librenms,
    librenms_id = coalesce(EXCLUDED.librenms_id, d.librenms_id),
    netdisco_known = EXCLUDED.netdisco_known,
    netdisco_job = CASE WHEN EXCLUDED.netdisco_known THEN '' ELSE d.netdisco_job END,
    attempts = CASE WHEN EXCLUDED.state IN ('aguardando', 'falhou') THEN d.attempts ELSE 0 END,
    next_attempt_at = CASE WHEN EXCLUDED.state IN ('aguardando', 'falhou') THEN d.next_attempt_at END,
    state_since = CASE WHEN d.state = EXCLUDED.state THEN d.state_since ELSE now() END,
    updated_at = now()
WHERE @overwrite::boolean OR d.state NOT IN ('aguardando', 'falhou', 'bloqueado', 'dry_run');

-- name: SetInventoryRetry :exec
-- Agenda a próxima tentativa do device (provision_retry); NULL desagenda.
UPDATE device_inventory SET next_attempt_at = sqlc.narg('next_attempt_at') WHERE netbox_id = @netbox_id;

-- name: ListDeviceInventory :many
-- O inventário para a tela Provisionamento: primeiro o que precisa de
-- atenção, depois por nome.
SELECT * FROM device_inventory
WHERE (sqlc.narg('state')::text IS NULL OR state = sqlc.narg('state'))
ORDER BY CASE state WHEN 'falhou' THEN 0 WHEN 'bloqueado' THEN 1 WHEN 'aguardando' THEN 2 WHEN 'dry_run' THEN 3
                    WHEN 'provisionado' THEN 5 ELSE 4 END, name
LIMIT @max_rows;

-- name: CountDeviceInventory :many
SELECT state, count(*)::int AS n FROM device_inventory GROUP BY state ORDER BY state;

-- name: GetDeviceInventory :one
SELECT * FROM device_inventory WHERE netbox_id = @netbox_id;

-- name: MarkInventoryDeleted :execrows
-- Devices do inventário que o ciclo completo não achou mais no NetBox
-- (exclusão sem webhook): passam a excluido, sem tentativa agendada. Só
-- as linhas gravadas antes de @before (o começo do ciclo): um device criado
-- enquanto o ciclo rodava não estava na leitura do NetBox.
UPDATE device_inventory
SET state = 'excluido', reasons = '{}', attempts = 0, next_attempt_at = NULL, state_since = now(), updated_at = now()
WHERE state <> 'excluido' AND NOT (netbox_id = ANY (@present::int[])) AND updated_at < @before;

-- name: TakeDueInventoryRetries :many
-- Devices com tentativa vencida (provision_retry), sem os que um approver
-- marcou como exceção numa pendência de provisionamento. A tentativa sai
-- da agenda na mesma transação em que o provision_device entra na fila; o
-- provision_device agenda a seguinte.
UPDATE device_inventory SET next_attempt_at = NULL
WHERE netbox_id IN (
    SELECT i.netbox_id FROM device_inventory i
    WHERE i.next_attempt_at <= now()
      AND NOT EXISTS (SELECT 1 FROM pending_items p
                      WHERE p.object_key = 'netbox-device:' || i.netbox_id
                        AND p.kind = ANY (@kinds::text[]) AND p.status = 'exception')
    ORDER BY i.next_attempt_at
    LIMIT @max_rows
    FOR UPDATE SKIP LOCKED)
RETURNING netbox_id;

-- name: InventoryRetryScheduled :many
-- Devices com tentativa agendada para depois de agora: a varredura do
-- reconcile automático não os põe na fila antes da hora (provision_retry).
SELECT netbox_id FROM device_inventory WHERE next_attempt_at > now();

-- name: DevicesWithProvisionException :many
-- Devices com pendência de provisionamento marcada como exceção por um
-- approver: nem a varredura automática nem o provision_retry os tentam.
SELECT DISTINCT substring(object_key FROM 'netbox-device:([0-9]+)')::int AS netbox_id
FROM pending_items
WHERE kind = ANY (@kinds::text[]) AND status = 'exception'
  AND object_key ~ '^netbox-device:[0-9]+$';

-- name: ListSyncMatrix :many
-- A matriz de sincronização (M4.17, R0): cada device do cadastro com o que
-- o último provisionamento viu dele no NetBox, no LibreNMS e no Netdisco.
SELECT p.id AS registry_id, p.mgmt_ip, p.name AS registry_name, p.monitored, p.retired_at, p.netbox_id, p.origin,
       i.name AS netbox_name, i.primary_ip, i.netbox_status, i.state, i.reasons, i.librenms, i.librenms_id,
       i.netdisco_known, i.netdisco_job, i.updated_at AS checked_at,
       -- A entrada do device no device_auth do Netdisco (ADR 0011).
       (CASE
           WHEN dc.device_id IS NULL THEN 'sem_snmp'
           WHEN lower(coalesce(dc.version, '')) NOT IN ('', 'v1', 'v2c') THEN 'snmp_v3'
           WHEN e.device_id IS NULL THEN 'ausente'
           WHEN e.ip <> p.mgmt_ip OR e.revision <> dc.revision THEN 'desatualizada'
           WHEN s.restarted_at IS NULL OR s.restarted_at < e.written_at THEN 'aguardando_reinicio'
           ELSE 'em_dia'
       END)::text AS device_auth
FROM portal_devices p
LEFT JOIN device_inventory i ON i.netbox_id = p.netbox_id
LEFT JOIN device_credentials dc ON dc.device_id = p.id AND dc.kind = 'snmp'
LEFT JOIN netdisco_auth_entries e ON e.device_id = p.id
LEFT JOIN netdisco_auth_state s ON true
WHERE p.deleted_at IS NULL
ORDER BY p.retired_at IS NOT NULL, COALESCE(p.name, host(p.mgmt_ip))
LIMIT @max_rows;

-- name: ListInventoryOutsideRegistry :many
-- Devices do NetBox que o inventário vê e nenhum cadastro ativo liga: o
-- próximo ciclo completo os adota (R0).
SELECT i.netbox_id, i.name, i.primary_ip, i.state, i.updated_at
FROM device_inventory i
WHERE i.state <> 'excluido'
  AND NOT EXISTS (SELECT 1 FROM portal_devices p WHERE p.netbox_id = i.netbox_id AND p.deleted_at IS NULL)
ORDER BY i.name
LIMIT @max_rows;
