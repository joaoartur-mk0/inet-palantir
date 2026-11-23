-- name: InsertWebhookEvent :execrows
-- Registra um webhook do NetBox. O mesmo evento (request_id, model,
-- object_id, event) repetido não grava nada (0 linhas): o NetBox reenviou e
-- ele não é reprocessado (R3, migração 00003).
INSERT INTO webhook_events (request_id, model, event, object_id, username, ignored)
VALUES (@request_id, @model, @event, @object_id, @username, @ignored)
ON CONFLICT (request_id, model, object_id, event) DO NOTHING;
