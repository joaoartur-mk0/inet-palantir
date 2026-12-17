-- name: ListPortalDevices :many
-- Todos os cadastros do portal, ativos primeiro.
SELECT * FROM portal_devices ORDER BY retired_at IS NOT NULL, mgmt_ip, id;

-- name: ListActivePortalDevices :many
-- Os cadastros entregues ao ciclo como a fonte "portal".
SELECT * FROM portal_devices WHERE retired_at IS NULL AND deleted_at IS NULL ORDER BY mgmt_ip;

-- name: GetPortalDevice :one
SELECT * FROM portal_devices WHERE id = @id;

-- name: CreatePortalDevice :one
INSERT INTO portal_devices (mgmt_ip, name, platform, model, site, role, credential_profile, description, monitored, created_by, updated_by)
VALUES (@mgmt_ip, @name, @platform, @model, @site, @role, @credential_profile, @description, @monitored, @user_name, @user_name)
RETURNING *;

-- name: UpdatePortalDevice :one
UPDATE portal_devices
SET mgmt_ip = @mgmt_ip, name = @name, platform = @platform, model = @model, site = @site, role = @role,
    credential_profile = @credential_profile, description = @description, monitored = @monitored,
    updated_by = @user_name, updated_at = now()
WHERE id = @id AND retired_at IS NULL
RETURNING *;

-- name: SetPortalDeviceNetBoxID :exec
UPDATE portal_devices SET netbox_id = @netbox_id WHERE id = @id;

-- name: RetirePortalDevice :one
UPDATE portal_devices SET retired_by = @user_name, retired_at = now()
WHERE id = @id AND retired_at IS NULL
RETURNING *;

-- name: CreateRegistryDevice :one
-- Cadastro que não nasce no formulário (ADR 0010): device aprovado da fila
-- de descobertos (origin descoberto) ou adotado do NetBox (origin netbox,
-- já com o netbox_id).
-- O adotado já nasce com os valores do NetBox: os campos do portal valem
-- dali em diante (owned_at).
INSERT INTO portal_devices (mgmt_ip, name, platform, model, site, role, description, monitored, origin, netbox_id,
    credential_profile, created_by, updated_by, owned_at)
VALUES (@mgmt_ip, @name, @platform, @model, @site, @role, @description, @monitored, @origin, @netbox_id,
    @credential_profile, @user_name, @user_name, CASE WHEN @owned::boolean THEN now() END)
RETURNING *;

-- name: ClearPortalDeviceNetBoxID :exec
-- O device do NetBox sumiu sem a exclusão pelo portal: o cadastro volta a
-- ser declarado e o ciclo o recria (R8, ADR 0010).
UPDATE portal_devices SET netbox_id = NULL WHERE id = @id AND deleted_at IS NULL;

-- name: ListLinkedPortalDevices :many
-- Cadastros ativos ou saindo, ligados a um device do NetBox.
SELECT * FROM portal_devices WHERE netbox_id IS NOT NULL AND deleted_at IS NULL ORDER BY id;

-- name: GetPortalDeviceByNetBoxID :many
-- O cadastro (não excluído) do device do NetBox.
SELECT * FROM portal_devices WHERE netbox_id = @netbox_id AND deleted_at IS NULL;

-- name: RegistryHasDevice :one
-- Um cadastro ativo (não excluído pelo portal nem saindo) com o device do
-- NetBox ou o IP: o device excluído do NetBox fora do portal (R8).
SELECT EXISTS (
    SELECT 1 FROM portal_devices
    WHERE deleted_at IS NULL AND retired_at IS NULL
      AND (netbox_id = @netbox_id OR mgmt_ip = sqlc.narg(ip)::inet)
);

-- name: SetPortalDeviceBaseline :execrows
-- Ponto de partida dos campos do portal (ADR 0010): o cadastro ligado toma
-- os valores atuais do device no NetBox uma vez; dali em diante, a edição
-- direta no NetBox é desfeita.
UPDATE portal_devices SET name = @name, platform = @platform, model = @model, site = @site, role = @role,
    description = @description, monitored = @monitored, owned_at = now(), updated_by = @user_name, updated_at = now()
WHERE id = @id AND owned_at IS NULL AND deleted_at IS NULL;
