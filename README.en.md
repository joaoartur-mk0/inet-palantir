# INET Palantir

[Português](README.md) · **English**

**Central network management for an internet provider, written in Go.** It keeps NetBox, Netdisco and LibreNMS in sync with a single device registry, documents what actually exists on the network, and shows where each system disagrees.

![Sync matrix: every device across Palantir, NetBox, LibreNMS and Netdisco](docs/img/sincronizacao.png)

## The problem

A provider runs several tools on the same network: **NetBox** documents it, **Netdisco** discovers the L2 topology and **LibreNMS** monitors it. Without integration, each device is registered three times, the documentation goes stale and nobody knows which system is right.

## What it does

- **One registry.** Devices are created, edited and deleted in the portal, and Palantir replicates them to all three systems. Whatever it cannot fix becomes a pending item with a reason.
- **Automatic documentation.** Interfaces, IPs, VLANs, cables and links seen on the network go into NetBox, and every disagreement between sources is recorded.
- **Physical map and VLAN paths.** It shows links with no documented cable, ports that are down, VLANs with no origin and loops, with Graphviz and draw.io export.
- **Audited decisions.** Operators approve discovered devices and mark exceptions in the portal; a daily summary goes to Telegram.

It covers MikroTik, Huawei, Datacom and ZTE equipment and **never writes to any of it**.

| Physical map | Pending items with reasons |
| --- | --- |
| ![Physical map of a site](docs/img/mapa.png) | ![Pending items opened by the sync cycle](docs/img/pendencias.png) |

Screenshots come from the local environment, with fictitious or anonymized data, after approving the discovered devices and enabling writes against the fake services. The interface is in Portuguese.

## Decisions that shaped it

- **What is the source of truth?** It used to be NetBox. In production, devices deleted there came back through the import and never reached Netdisco. [ADR 0010](docs/adr/0010-palantir-gerencia-principal.md) moved the source to Palantir's own registry: anything deleted or edited elsewhere is restored, and deletion cascades to every system.
- **How do you automate writes without causing an incident?** Everything starts in simulation ([ADR 0004](docs/adr/0004-simulacao-padrao.md)). Every function that writes outside Palantir takes the mode explicitly, and in `dry-run` nothing is sent. Running again never duplicates or deletes.
- **What if the sources disagree?** The order is fixed: Netdisco wins on topology and VLANs, LibreNMS on state. Each disagreement is stored with both values and the rule applied ([ADR 0007](docs/adr/0007-divergencias-no-postgres.md)).

## Stack and quality

- **Go**, Gin, PostgreSQL 16, sqlc, goose and River (jobs on PostgreSQL, no Redis), shipped as a single binary.
- **Portal** built with `html/template`, htmx and Cytoscape.js, embedded in the binary with no front-end build.
- **Tests** named after the domain rule they prove, a real PostgreSQL for database tests, and an end-to-end script against a local NetBox.
- **CI** with lint, generated-code check, build, `govulncheck`, `gosec` and `opengrep`.
- **Secrets** encrypted with AES-256-GCM, with the master key kept outside the database. The one exception is in [ADR 0011](docs/adr/0011-device-auth-do-netdisco.md).

## Run it locally

You need Docker with Compose, `make` and `curl`. The environment has a local NetBox and fake Netdisco and LibreNMS servers; no equipment is contacted.

```bash
make docker-up
```

```bash
make docker-seed
```

The portal is at `http://127.0.0.1:8080` and expects the user in the `X-Forwarded-User` header (`noc-chefe` can approve, any other name is read-only).

## Status and limits

Current version: **0.5.5**. Version 0.6, topology and VLANs, is in progress.

- The registry as the source and the cascading deletion are in the code but not in a released version yet.
- Data comes only from what Netdisco and LibreNMS read over SNMP. Direct collection is planned for after 1.0.
- The rest of the documentation is in Portuguese; start at the [index](docs/README.md).
