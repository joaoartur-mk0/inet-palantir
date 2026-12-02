-- name: MarkLinksAbsent :exec
-- Registra as conexões não vistas neste ciclo; a primeira ausência fica.
INSERT INTO link_absences (link_key)
SELECT unnest(@keys::text[])
ON CONFLICT (link_key) DO UPDATE SET last_missing = now();

-- name: ClearLinkAbsences :execrows
-- Conexões vistas de novo, ou que não existem mais no NetBox, saem.
DELETE FROM link_absences WHERE link_key = ANY (@keys::text[]);

-- name: PruneLinkAbsences :execrows
-- Tira as linhas de conexões que não estão mais na lista acompanhada.
DELETE FROM link_absences WHERE NOT (link_key = ANY (@keep::text[]));

-- name: LinksAbsentSince :many
-- Conexões ausentes desde antes de @before (passaram do prazo).
SELECT link_key FROM link_absences WHERE first_missing <= @before ORDER BY link_key;
