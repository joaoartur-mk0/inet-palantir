-- Caminhos de VLAN (tarefa M6.1). Cada ciclo completo troca o conjunto
-- inteiro numa só instrução: o que não veio no ciclo sai, o resto é
-- regravado. É o banco do Palantir; nada vai para fora (R2 não se aplica).

-- name: ReplaceVLANPaths :exec
WITH novos AS (
    SELECT (p->>'vlan')::int AS vlan_id, p->>'status' AS status,
           coalesce(p->'hops', '[]'::jsonb) AS hops, p - 'hops' AS detail
    FROM jsonb_array_elements(@paths::jsonb) AS p
), removidos AS (
    DELETE FROM vlan_paths v
    WHERE v.vlan_group = 'global'
      AND NOT EXISTS (SELECT 1 FROM novos n WHERE n.vlan_id = v.vlan_id)
)
INSERT INTO vlan_paths (vlan_id, vlan_group, status, hops, detail)
SELECT vlan_id, 'global', status, hops, detail FROM novos
ON CONFLICT (vlan_group, vlan_id) DO UPDATE
SET status = EXCLUDED.status, hops = EXCLUDED.hops, detail = EXCLUDED.detail, computed_at = now();

-- name: ListVLANPaths :many
SELECT vlan_id, status, hops, detail, computed_at FROM vlan_paths
WHERE vlan_group = 'global'
ORDER BY vlan_id;

-- name: GetVLANPath :one
SELECT vlan_id, status, hops, detail, computed_at FROM vlan_paths
WHERE vlan_group = 'global' AND vlan_id = @vlan_id;

-- name: FindingsByVLAN :many
-- Findings de VLAN abertos de uma VLAN (M6.2, detail.vlan), os mais graves
-- primeiro.
SELECT * FROM findings
WHERE resolved_at IS NULL AND detail->>'origem' = 'vlanpath' AND detail->>'vlan' = @vlan::text
ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END, kind, object_key;
