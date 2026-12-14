-- name: ListPortalDevices :many
-- Todos os cadastros do portal, ativos primeiro.
SELECT * FROM portal_devices ORDER BY retired_at IS NOT NULL, mgmt_ip, id;

-- name: ListActivePortalDevices :many
-- Os cadastros entregues ao ciclo como a fonte "portal".
SELECT * FROM portal_devices WHERE retired_at IS NULL ORDER BY mgmt_ip;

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
