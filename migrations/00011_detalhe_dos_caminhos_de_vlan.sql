-- Detalhe dos caminhos de VLAN (tarefa M6.1).
--
-- hops guarda os passos do percurso; detail guarda o resto do caminho:
-- nome da VLAN, origens, laço, devices não alcançados e por que o caminho
-- é parcial. Só o ciclo completo (todas as fontes) troca os caminhos.

-- +goose Up
ALTER TABLE vlan_paths ADD COLUMN detail jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE vlan_paths DROP COLUMN detail;
