-- Foto da topologia para o mapa físico (tarefa M4.4). Fica só a mais
-- recente: o mapa mostra o estado de agora, e o banco não cresce a cada
-- ciclo.

-- name: ReplaceTopologySnapshot :exec
WITH old AS (DELETE FROM observed_snapshots WHERE source = 'topologia')
INSERT INTO observed_snapshots (source, payload, device_count)
VALUES ('topologia', @payload, @device_count);

-- name: LatestTopologySnapshot :one
SELECT id, taken_at, payload FROM observed_snapshots
WHERE source = 'topologia'
ORDER BY taken_at DESC, id DESC
LIMIT 1;

-- Só o id da foto mais recente: o portal guarda a foto já lida e só a lê de
-- novo quando o id muda.
-- name: LatestTopologySnapshotID :one
SELECT id FROM observed_snapshots
WHERE source = 'topologia'
ORDER BY taken_at DESC, id DESC
LIMIT 1;
