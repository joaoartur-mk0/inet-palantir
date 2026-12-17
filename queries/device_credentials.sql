-- name: ListDeviceCredentials :many
-- As credenciais cifradas de um device (M4.13); só quem tem a chave mestra
-- as abre.
SELECT * FROM device_credentials WHERE device_id = @device_id ORDER BY kind;

-- name: ListAllDeviceCredentials :many
-- Todas as credenciais cifradas, para o provisionamento e a rotação da chave.
SELECT * FROM device_credentials ORDER BY device_id, kind;

-- name: UpsertDeviceCredential :exec
-- revision vem de quem grava: sobe só quando o valor muda.
INSERT INTO device_credentials (device_id, kind, username, version, key_id, nonce, ciphertext, revision, updated_by)
VALUES (@device_id, @kind, @username, @version, @key_id, @nonce, @ciphertext, @revision, @user_name)
ON CONFLICT (device_id, kind) DO UPDATE SET username = EXCLUDED.username, version = EXCLUDED.version,
    key_id = EXCLUDED.key_id, nonce = EXCLUDED.nonce, ciphertext = EXCLUDED.ciphertext, revision = EXCLUDED.revision,
    updated_by = EXCLUDED.updated_by, updated_at = now();

-- name: DeleteDeviceCredential :execrows
DELETE FROM device_credentials WHERE device_id = @device_id AND kind = @kind;

-- name: DeleteDeviceCredentials :execrows
DELETE FROM device_credentials WHERE device_id = @device_id;

-- name: LockDeviceCredentials :exec
-- Serializa a cópia dos perfis antigos para os devices.
SELECT pg_advisory_xact_lock(hashtext('inet-palantir/device-credentials'));

-- name: ListDevicesWithProfile :many
-- Cadastros que ainda apontam para um perfil de credenciais (antes da 0010).
SELECT id, credential_profile FROM portal_devices
WHERE credential_profile IS NOT NULL AND credential_profile <> '' AND deleted_at IS NULL
ORDER BY id;

-- name: ClearPortalDeviceProfile :exec
UPDATE portal_devices SET credential_profile = NULL WHERE id = @id;

-- name: GetDeviceCredentialByNetBoxID :many
-- A credencial de um tipo do device do cadastro ligado ao device do NetBox
-- (provisionamento, M4.14). Vazia: o device não está no cadastro ou não tem
-- esse tipo.
SELECT dc.* FROM device_credentials dc
JOIN portal_devices p ON p.id = dc.device_id
WHERE p.netbox_id = @netbox_id AND p.deleted_at IS NULL AND p.retired_at IS NULL AND dc.kind = @kind;

-- name: SetLibreNMSRevision :execrows
-- A revisão da SNMP com que o device do NetBox ficou cadastrado no LibreNMS.
UPDATE device_credentials dc SET librenms_revision = @revision
FROM portal_devices p
WHERE p.id = dc.device_id AND p.netbox_id = @netbox_id AND p.deleted_at IS NULL AND p.retired_at IS NULL
    AND dc.kind = 'snmp' AND dc.revision = @revision;

-- name: DeviceCredentialWasRemoved :one
-- O tipo de credencial já foi tirado do device antes (histórico, sem valor).
SELECT EXISTS (SELECT 1 FROM secrets_history WHERE name = @name AND action = 'remove')::boolean AS removed;

-- name: SetLibreNMSRevisionUnknown :exec
-- A SNMP volta ao device depois de ter saído: a community com que ele está
-- no LibreNMS é desconhecida (-1), e o provisionamento o recadastra com a
-- nova em vez de adotá-lo (R8, ADR 0010).
UPDATE device_credentials SET librenms_revision = -1 WHERE device_id = @device_id AND kind = @kind;
