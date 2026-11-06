# ADR 0002: Produção em LXC; Docker só para testes

- Estado: aceita
- Data: 2026-11-06

## Contexto

A INET já opera Proxmox; NetBox e Netdisco usam PostgreSQL.

## Decisão

Produção em LXC não privilegiado com systemd e PostgreSQL local. A imagem Docker existe só para o ambiente local e não é publicada.

## Consequências

Duas formas de execução a manter (unit systemd e compose). Algumas opções de isolamento do systemd podem não funcionar no LXC e precisam ser validadas na instalação.
