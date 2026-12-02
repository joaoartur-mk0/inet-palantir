-- Ausência das conexões do NetBox (tarefa M4.7).
--
-- Uma conexão (cabo ou wireless link) que nenhuma fonte vê passa a ser
-- contada aqui; depois do prazo (reconcile.link_absence_grace, padrão
-- 24 h) o Palantir a passa para decommissioning, sem apagar (R4). Quando
-- ela é vista de novo, a linha sai.

-- +goose Up
CREATE TABLE link_absences (
    link_key       text        PRIMARY KEY,   -- cable:<id> ou wireless:<id> do NetBox
    first_missing  timestamptz NOT NULL DEFAULT now(),
    last_missing   timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE link_absences;
