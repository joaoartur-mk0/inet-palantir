-- name: UpsertIDMap :one
-- Grava o vínculo de um objeto entre as ferramentas. Idempotente (R3): repetir
-- com os mesmos valores não cria linha nova; valores nulos não apagam os já
-- conhecidos.
INSERT INTO id_map (kind, canonical_key, netbox_id, librenms_id, netdisco_key)
VALUES (@kind, @canonical_key, @netbox_id, @librenms_id, @netdisco_key)
ON CONFLICT (kind, canonical_key) DO UPDATE SET
    netbox_id    = COALESCE(EXCLUDED.netbox_id, id_map.netbox_id),
    librenms_id  = COALESCE(EXCLUDED.librenms_id, id_map.librenms_id),
    netdisco_key = COALESCE(EXCLUDED.netdisco_key, id_map.netdisco_key),
    updated_at   = CASE
        WHEN (id_map.netbox_id, id_map.librenms_id, id_map.netdisco_key)
             IS NOT DISTINCT FROM
             (COALESCE(EXCLUDED.netbox_id, id_map.netbox_id),
              COALESCE(EXCLUDED.librenms_id, id_map.librenms_id),
              COALESCE(EXCLUDED.netdisco_key, id_map.netdisco_key))
        THEN id_map.updated_at
        ELSE now()
    END
RETURNING *;

-- name: GetIDMap :one
SELECT * FROM id_map
WHERE kind = @kind AND canonical_key = @canonical_key;
