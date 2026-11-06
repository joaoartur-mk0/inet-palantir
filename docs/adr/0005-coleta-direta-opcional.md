# ADR 0005: Coleta direta opcional e desligada por padrão

- Estado: aceita
- Data: 2026-11-06

## Contexto

Nem todo equipamento terá API ou SSH liberado; acesso direto à rede é sensível.

## Decisão

Coleta direta só com chave geral, método habilitado na configuração e custom field `palantir_collect` no device (R13). SSH só com lista permitida de comandos (R1).

## Consequências

Sem coleta direta, o Palantir usa só o SNMP do Netdisco e do LibreNMS; o portal mostra a cobertura de cada equipamento.
