-- name: InsertProvisioningLog :exec
-- Uma ação de provisionamento no LibreNMS ou no Netdisco, inclusive em
-- dry-run (result skipped), para auditoria.
INSERT INTO provisioning_log (netbox_id, target, action, mode, result, detail)
VALUES (@netbox_id, @target, @action, @mode, @result, @detail);

-- name: ResolvePendingItem :execrows
-- Fecha a pendência aberta de @kind para o objeto, sem decisão humana: o
-- motivo deixou de existir (ex.: o device ganhou a tag monitorar).
UPDATE pending_items
SET status = 'resolved', decided_by = 'palantir', decided_at = now()
WHERE kind = @kind AND object_key = @object_key AND status = 'open';

-- name: GetDeviceIDMapByNetBoxID :one
-- Vínculo de um device pelo id do NetBox, para desprovisionar um device já
-- excluído de lá.
SELECT * FROM id_map
WHERE kind = 'device' AND netbox_id = @netbox_id
ORDER BY updated_at DESC
LIMIT 1;

-- name: OtherDevicesWithLibreNMSID :many
-- Outros devices do NetBox ligados ao mesmo device do LibreNMS: antes de
-- desativar ou remover, o vínculo pode já ser de um device recriado.
SELECT netbox_id::int AS netbox_id FROM id_map
WHERE kind = 'device' AND librenms_id = @librenms_id
  AND netbox_id IS NOT NULL AND netbox_id <> @except_netbox_id;

-- name: LastMarker :one
-- Último marco de saída do device (target netbox): decommission quando o
-- device passou a sair (decommissioning ou exclusão), restore quando
-- voltou. A carência da remoção conta do decommission (R8).
SELECT action, created_at
FROM provisioning_log
WHERE netbox_id = @netbox_id AND target = 'netbox' AND action IN ('decommission', 'restore', 'removed')
  AND mode = @mode
ORDER BY id DESC
LIMIT 1;

-- name: TryLockDevice :one
-- Trava consultiva por device (sessão): um provisionamento ou remoção do
-- mesmo device por vez. @class separa estas travas das outras do banco.
SELECT pg_try_advisory_lock(@class::int, @netbox_id::int) AS locked;

-- name: UnlockDevice :exec
SELECT pg_advisory_unlock(@class::int, @netbox_id::int);

-- name: CountDiscovers :one
-- Discovers com sucesso (apply) do device no Netdisco desde o fim do último
-- ciclo de saída (marco restore ou removed): o primeiro marca o cadastro a
-- conferir no post_provision_check.
SELECT count(*) FROM provisioning_log l
WHERE l.netbox_id = @netbox_id AND l.target = 'netdisco' AND l.action = 'discover'
  AND l.mode = 'apply' AND l.result = 'ok'
  AND l.id > coalesce((SELECT max(p.id) FROM provisioning_log p
                       WHERE p.netbox_id = @netbox_id AND p.target = 'netbox'
                         AND p.action IN ('restore', 'removed') AND p.mode = 'apply'), 0);

-- name: CountRemovedSinceExit :one
-- Pedidos de remoção (marco removed) desde o último decommission do device.
SELECT count(*) FROM provisioning_log l
WHERE l.netbox_id = @netbox_id AND l.target = 'netbox' AND l.action = 'removed' AND l.mode = @mode
  AND l.id > coalesce((SELECT max(p.id) FROM provisioning_log p
                       WHERE p.netbox_id = @netbox_id AND p.target = 'netbox'
                         AND p.action = 'decommission' AND p.mode = @mode), 0);

-- name: DevicesWithProvisionPending :many
-- Devices (netbox_id) com pendência de provisionamento aberta ou marcada
-- como exceção: a varredura do reconcile agendado não os põe na fila de
-- novo (M4.9), para não sondar a cada ciclo um device que o LibreNMS
-- recusou; o Sincronizar do portal e o próximo evento do device tentam.
SELECT DISTINCT substring(object_key FROM 'netbox-device:([0-9]+)')::int AS netbox_id
FROM pending_items
WHERE kind = ANY (@kinds::text[]) AND status IN ('open', 'exception')
  AND object_key ~ '^netbox-device:[0-9]+$';

-- name: DevicesProvisionedSince :many
-- Devices com cadastro, reativação ou descoberta pedidos (ou simulados, em
-- dry-run) desde @since: a varredura do reconcile agendado espera antes de
-- pedir de novo (M4.9), para um device que a ferramenta não consegue
-- cadastrar não ser sondado, nem anunciado no Telegram, a cada ciclo.
SELECT DISTINCT netbox_id FROM provisioning_log
WHERE target IN ('librenms', 'netdisco') AND action IN ('ensure', 'enable', 'discover')
  AND created_at >= @since;
