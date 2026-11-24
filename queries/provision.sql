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

-- name: LastDisabled :one
-- Última desativação do device no LibreNMS (início da carência, R8),
-- também em dry-run. NULL quando nunca foi desativado.
SELECT max(created_at)::timestamptz AS at
FROM provisioning_log
WHERE netbox_id = @netbox_id AND target = 'librenms' AND action = 'disable' AND result IN ('ok', 'skipped');
