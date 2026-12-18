# ADR 0011: o Palantir mantém o device_auth do Netdisco

- Estado: aceita (implementação na tarefa M4.18)
- Data: 2026-12-18
- Muda: a regra R10 (exceção para o `deployment.yml` do Netdisco) e completa a R2 e a R8

## Contexto

Todo Netdisco da INET é a série 2 (2.117 em produção). O `discover` de um device só funciona se o Netdisco tiver a community SNMP dele, e o Netdisco só a lê do `device_auth` do `deployment.yml` (`~/environments/deployment.yml` do usuário do Netdisco), carregado quando o backend sobe. A API do Netdisco (`docs/apis/netdisco/`) não tem nenhuma rota para credenciais.

Com a ADR 0010, cada device tem a própria credencial SNMP no cadastro do Palantir, mas o Netdisco continuava com o `device_auth` mantido à mão. Resultado: o `discover` falhava por SNMP (pendência `provision_netdisco_nao_descobriu`) em todo device cuja community não estava no arquivo, e a R0 nunca fechava para eles.

## Decisão

1. **O Palantir mantém um bloco do `device_auth`.** Entre os marcadores `# BEGIN palantir` e `# END palantir`, no início da lista `device_auth`, fica uma entrada por device do cadastro ativo, com Monitorar e com credencial SNMP: `tag: palantir-<id do cadastro>`, `only: <IP de gerência>` e `community`. O resto do arquivo, inclusive as entradas manuais, não é tocado. Arquivo sem `device_auth` ganha a lista com o bloco; bloco quebrado (marcador sem par, repetido) vira pendência e o arquivo não é gravado.
2. **Acesso por SSH ao host do Netdisco.** Usuário de serviço próprio, com chave privada fora do banco e do Git (`/etc/inet-palantir/`, 0600) e a chave do host fixada em `known_hosts` (sem ela, nada conecta). Só comandos de uma lista fixa, liberados um a um no sudo: como o dono do arquivo (`sudo -u <file_owner>`), ler o arquivo, gravar uma cópia temporária já com permissão 0600 e movê-la sobre a definitiva; e reiniciar o backend (`sudo systemctl restart <service>`). Em dry-run nada disso conecta. Prazo por conexão e comando configurável (R12).
3. **Modo.** A gravação e o reinício seguem `modes.provision` (R2): em dry-run, só o diff, com a community mascarada.
4. **Idempotência e reinício.** Sem diferença no bloco, nada é gravado nem reiniciado (R3). Mudanças próximas são juntadas, com intervalo mínimo entre reinícios (`netdisco.device_auth.restart_interval`), porque cada reinício interrompe os jobs em curso no Netdisco. O `discover` de um device espera a entrada dele estar no arquivo.
5. **Exclusão.** A exclusão pelo portal tira a entrada do device junto com a cascata (R4, R8).
6. **Desligado por padrão** (`netdisco.device_auth.enabled: false`). Sem ele, o comportamento é o da 0.5.5: o `device_auth` continua manual.

## Consequências

- **R10** ganha uma exceção: a community SNMP dos devices fica em texto puro no `deployment.yml` do Netdisco, porque o Netdisco não lê valor cifrado. O arquivo fica com permissão 0600 do usuário do Netdisco; a community nunca vai para log, diff, journal, portal ou Git.
- **R2**: a gravação do `deployment.yml` e o reinício do backend são gravações no Netdisco e recebem `Mode`.
- **R8**: a entrada sai do arquivo só pela exclusão no portal ou quando o device deixa de ter SNMP ou Monitorar; ausência em qualquer outro caso é regravada.
- A instalação ganha passos no host do Netdisco: o usuário de serviço, a permissão de gravar o arquivo e a regra de sudo do reinício (`docs/operacao/deploy-lxc.md`).
- Limites: só SNMP v1/v2c (community); a entrada vale para o IP de gerência do cadastro, e um device que o Netdisco conhece por um alias continua dependendo de entrada manual.
- O acesso é a um servidor, não a um equipamento de rede: a R1 e a R13 não se aplicam, e o código fica fora de `internal/collectors/`.
