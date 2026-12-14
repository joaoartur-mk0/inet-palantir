-- Cadastro do portal declara se o device vai ao LibreNMS e ao Netdisco
-- (tarefa M4.11). monitored = true põe a tag monitorar na criação (R7);
-- false cria o device sem ela, e o inventário o mostra como
-- nao_monitorado. Depois de criado, a tag muda só no NetBox (R5).

-- +goose Up
ALTER TABLE portal_devices ADD COLUMN monitored boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE portal_devices DROP COLUMN monitored;
