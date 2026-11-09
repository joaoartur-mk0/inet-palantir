-- name: TableExists :one
-- Só leitura: o /readyz nunca cria tabela. Resolve o nome pelo search_path,
-- como os SELECT abaixo.
SELECT (to_regclass(@name::text) IS NOT NULL)::boolean AS exists;

-- name: GooseAppliedVersions :many
-- Vale a linha mais recente de cada versão: o provider do goose apaga a linha
-- ao reverter, mas a API antiga registra a reversão com is_applied = false.
-- A versão 0 é a linha inicial que o goose cria junto com a tabela.
SELECT version_id FROM (
    SELECT DISTINCT ON (version_id) version_id, is_applied
    FROM goose_db_version
    ORDER BY version_id, id DESC
) ultimas
WHERE is_applied AND version_id > 0
ORDER BY version_id;

-- name: RiverAppliedVersions :many
SELECT version FROM river_migration WHERE line = 'main' ORDER BY version;

-- name: AcquireMigrationLock :exec
-- Lock consultivo de sessão que serializa palantir migrate (River e goose).
-- É liberado ao fechar a conexão dedicada que o obteve.
SELECT pg_advisory_lock(@key::bigint);
