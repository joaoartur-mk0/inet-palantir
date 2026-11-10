# Contratos externos

Contratos das versões instaladas das três ferramentas integradas. O código é escrito contra estes arquivos: **nunca invente rota, campo ou parâmetro**. O que um contrato não cobre fica registrado como "a confirmar" no README de cada ferramenta.

| Ferramenta | Versão | Contrato | Modelos de resposta | Autenticação | Cliente |
| --- | --- | --- | --- | --- | --- |
| NetBox | 4.7.4 | [netbox/openapi.json](netbox/openapi.json) (OpenAPI 3.0.3) | no próprio schema | `Authorization: Bearer nbt_<key>.<token>` (só tokens v2) | gerado com `oapi-codegen`, filtrado às rotas usadas |
| Netdisco | 2.117000 | [netdisco/swagger.json](netdisco/swagger.json) (Swagger 2.0, sem schemas de resposta) | [netdisco/respostas.md](netdisco/respostas.md), observados na produção | `Authorization: <api_key>` | escrito à mão |
| LibreNMS | 26.10.2 | documentação oficial da API v0 em [librenms/](librenms/index.md) | [librenms/respostas.md](librenms/respostas.md), observados na produção | `Authorization: Bearer <token>` | escrito à mão |

Detalhes, rotas usadas por versão do Palantir, rotas proibidas e pendências:

- [netbox/README.md](netbox/README.md)
- [netdisco/README.md](netdisco/README.md) (exemplos de relatórios em [netdisco/API.md](netdisco/API.md))
- [librenms/README.md](librenms/README.md)

## Como os contratos foram obtidos (2026-11-09)

- **NetBox:** `GET /api/schema/?format=json` do NetBox local, na mesma versão da produção.
- **Netdisco e LibreNMS:** contrato publicado pela instância de produção. Os modelos de resposta foram inferidos de chamadas **só GET**, uma por vez, numa amostra de devices de cada fabricante. As respostas brutas ficam fora do Git, em `deploy/docker/.local/`, e os arquivos versionados têm só nomes e tipos de campos.

## Pendências que afetam o roadmap

| Pendência | Ferramenta | Afeta |
| --- | --- | --- |
| Não há rota de API para gravar topologia manual (o campo `manual_topo` existe nas portas) | Netdisco | M3.4 (0.4): decidir a via ou o escopo |
| Nomes das ações de job (`discover`, `delete`) não estão no contrato; ações desconhecidas falham em silêncio | Netdisco | M3.4 (0.4) |
| Colunas aceitas por `update_device_field` (`disabled`, `ignore`) | LibreNMS | M3.3 (0.4) |
| Versão de firmware é campo automático (R5), mas o NetBox não tem campo nativo e o cadastro base não define custom field; `Apply` ignora a mudança (`Skipped`) até a decisão | NetBox | 0.5 (reconciliação) |
| Permissões das contas de serviço `palantir` no Netdisco e no LibreNMS (os testes usaram chaves de administrador ou de leitura global); no NetBox local, a permissão `palantir-leitura` do seed | todas | 0.4 (escrita) |

Resolvida na 0.2: `exclude=config_context` não funciona no NetBox 4.7.4 e não é usado.

## Ao atualizar uma ferramenta

Exportar o contrato novo, substituir o arquivo desta pasta, refazer a coleta de modelos de resposta quando houver, regenerar os clientes e rodar `make test-integration` no laboratório antes de atualizar a produção (desenvolvimento.md, seção 8.4).
