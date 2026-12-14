-- name: ListSecrets :many
-- Os segredos cifrados (M4.10); só o processo com a chave mestra os abre.
SELECT * FROM secrets ORDER BY name;

-- name: LockSecrets :exec
-- Serializa as gravações de segredos (portal, CLI e rotação de chave).
SELECT pg_advisory_xact_lock(hashtext('inet-palantir/secrets'));

-- name: UpsertSecret :exec
INSERT INTO secrets (name, key_id, nonce, ciphertext, updated_by) VALUES (@name, @key_id, @nonce, @ciphertext, @user_name)
ON CONFLICT (name) DO UPDATE SET key_id = EXCLUDED.key_id, nonce = EXCLUDED.nonce, ciphertext = EXCLUDED.ciphertext,
    updated_by = EXCLUDED.updated_by, updated_at = now();

-- name: DeleteSecret :exec
DELETE FROM secrets WHERE name = @name;

-- name: InsertSecretHistory :exec
INSERT INTO secrets_history (name, action, key_id, changed_by) VALUES (@name, @action, @key_id, @user_name);

-- name: ListSecretHistory :many
-- As últimas trocas de segredos, mais recentes primeiro (sem valores).
SELECT * FROM secrets_history ORDER BY changed_at DESC, id DESC LIMIT @max_rows;
