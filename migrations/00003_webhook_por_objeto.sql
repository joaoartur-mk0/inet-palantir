-- Deduplicação de webhooks por objeto (M3.1, decisão de 2026-11-23).
--
-- O request_id do NetBox identifica a requisição HTTP, não o objeto: uma
-- edição em lote ou a criação de um device com as interfaces gera vários
-- webhooks com o mesmo request_id. Com a chave só por request_id da 00001,
-- só o primeiro seria processado. Um evento passa a ser identificado por
-- (request_id, model, object_id, event).

-- +goose Up
ALTER TABLE webhook_events DROP CONSTRAINT webhook_events_pkey;
ALTER TABLE webhook_events ADD PRIMARY KEY (request_id, model, object_id, event);
CREATE INDEX webhook_events_received_idx ON webhook_events (received_at);

-- +goose Down
-- Só volta se não houver dois eventos da mesma requisição.
DROP INDEX webhook_events_received_idx;
ALTER TABLE webhook_events DROP CONSTRAINT webhook_events_pkey;
ALTER TABLE webhook_events ADD PRIMARY KEY (request_id);
