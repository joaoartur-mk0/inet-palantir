-- Histórico de findings e pendências (decisão de 2026-11-11).
--
-- O UNIQUE (kind, object_key) da 00001 impedia que um item resolvido que
-- volta a acontecer (ex.: collect_failed do mesmo device) virasse linha
-- nova: o histórico se perdia ou a gravação falhava. Passa a valer só um
-- item ABERTO por (kind, object_key); os fechados ficam como histórico.

-- +goose Up
ALTER TABLE findings DROP CONSTRAINT findings_kind_object_key_key;
CREATE UNIQUE INDEX findings_open_key ON findings (kind, object_key) WHERE resolved_at IS NULL;
CREATE INDEX findings_key_idx ON findings (kind, object_key);

-- Pendência fechada: resolvida ou aplicada. Exceção aceita continua valendo
-- para o objeto e conta como aberta.
ALTER TABLE pending_items DROP CONSTRAINT pending_items_kind_object_key_key;
CREATE UNIQUE INDEX pending_items_open_key ON pending_items (kind, object_key)
    WHERE status NOT IN ('resolved', 'applied');
CREATE INDEX pending_items_key_idx ON pending_items (kind, object_key);

-- +goose Down
-- Só volta se não houver histórico (mais de uma linha por chave).
DROP INDEX pending_items_key_idx;
DROP INDEX pending_items_open_key;
ALTER TABLE pending_items ADD CONSTRAINT pending_items_kind_object_key_key UNIQUE (kind, object_key);

DROP INDEX findings_key_idx;
DROP INDEX findings_open_key;
ALTER TABLE findings ADD CONSTRAINT findings_kind_object_key_key UNIQUE (kind, object_key);
