# Netdisco: exemplos de chamadas e respostas (relatórios de device)

> Exemplos coletados pelo "Try it out" do Swagger UI da instância de produção (Netdisco 2.117000) em 2026-11-09 e **anonimizados**: chave de API, endereço do servidor, IPs, nomes e localizações de equipamentos e contatos foram trocados por valores fictícios, de forma consistente entre os exemplos (o mesmo equipamento tem sempre o mesmo IP e nome fictícios). Textos padrão de fabricante (Huawei, Teracom) foram mantidos. O modelo completo de cada rota está em [respostas.md](respostas.md).

Todas as chamadas seguem o mesmo formato; só a rota muda:

```bash
curl -X GET \
  'http://netdisco.exemplo:5000/api/v1/report/device/<relatorio>' \
  -H 'accept: application/json' \
  -H 'Authorization: <api_key>'
```

A chave vem de `POST /login` ou da conta de serviço (ver [README.md](README.md)); nunca a coloque em arquivo do repositório.

## deviceaddrnodns

IPs sem entrada de DNS. `GET /api/v1/report/device/deviceaddrnodns`

```jsonc
[
  {
    "ip": "10.0.0.6",
    "contact": "noc@exemplo.com.br",
    "alias": "10.0.0.6",
    "dns": null,
    "location": "OLT-ZTE-POP-A",
    "name": "olt-zte-pop-a"
  },
  {
    "dns": null,
    "alias": "10.0.1.1",
    "name": "S6720|POP-B",
    "location": "Beijing China",
    "contact": "R&D Beijing, Huawei Technologies Co., Ltd.",
    "ip": "198.51.100.1"
  }
  // ...
]
```

## devicebylocation

Inventário por localização. `GET /api/v1/report/device/devicebylocation`

```jsonc
[
  {
    "dns": null,
    "location": "",
    "name": "DM4370-POP-C",
    "ip": "203.0.113.160",
    "model": "enterprises.3709.1.2.137",
    "vendor": "Teracom Telematica Ltda."
  },
  {
    "vendor": "Teracom Telematica Ltda.",
    "model": "enterprises.3709.1.2.137",
    "ip": "198.51.100.7",
    "name": "DM4370-POP-D",
    "location": "",
    "dns": null
  }
  // ...
]
```

## devicednsmismatch

Nome do device diferente do DNS. `GET /api/v1/report/device/devicednsmismatch`

```jsonc
[
  {
    "ip": "198.51.100.7",
    "contact": "",
    "location": "",
    "name": "DM4370-POP-D",
    "dns": null
  },
  {
    "dns": null,
    "name": "DM4370-POP-C",
    "location": "",
    "contact": "",
    "ip": "203.0.113.160"
  }
  // ...
]
```

## deviceinventory

Inventário de devices. `GET /api/v1/report/device/deviceinventory`

```jsonc
[
  {
    "device_details": "DM4370",
    "ip": "203.0.113.160",
    "version": null,
    "serial": "",
    "vendor": "Teracom Telematica Ltda.",
    "model": "DM4370|enterprises.3709.1.2.137",
    "os": null,
    "location": "",
    "device_name": "DM4370-POP-C"
  },
  {
    "version": null,
    "serial": "",
    "ip": "198.51.100.7",
    "device_details": "DM4370",
    "location": "",
    "device_name": "DM4370-POP-D",
    "vendor": "Teracom Telematica Ltda.",
    "os": null,
    "model": "DM4370|enterprises.3709.1.2.137"
  }
  // ...
]
```

## devicemultipleaddresses

Devices com mais de um endereço. `GET /api/v1/report/device/devicemultipleaddresses`

```jsonc
[
  {
    "location": "Beijing China",
    "contact": "R&D Beijing, Huawei Technologies Co., Ltd.",
    "devname": "S6720|POP-B",
    "ip": "198.51.100.1",
    "count": 18
  },
  {
    "location": "",
    "contact": "",
    "devname": "NOVO - POP-E",
    "ip": "198.51.100.6",
    "count": 8
  }
  // ...
]
```
