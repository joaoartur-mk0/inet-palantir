-- Aprovações do portal (tarefa M4.3).
--
-- Um approver escolhe o site e a role de um device novo que as regras de
-- import.sites e import.roles não resolveram. A escolha vale só na
-- criação do device (R5) e fica registrada com quem decidiu.

-- +goose Up
CREATE TABLE import_overrides (
    device      text        PRIMARY KEY,   -- normalize.DeviceKey do nome
    site        text,                      -- slug do site escolhido
    role        text,                      -- slug da role escolhida
    decided_by  text        NOT NULL,
    decided_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (site IS NOT NULL OR role IS NOT NULL)
);

-- +goose Down
DROP TABLE import_overrides;
