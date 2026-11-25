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
SELECT count(*) FROM provisioning_log
WHERE netbox_id = @netbox_id AND target = 'netdisco' AND action = 'discover'
  AND mode = 'apply' AND result = 'ok'
  AND id > coalesce((SELECT max(p.id) FROM provisioning_log p
                     WHERE p.netbox_id = @netbox_id AND p.target = 'netbox'
                       AND p.action IN ('restore', 'removed') AND p.mode = 'apply'), 0);
