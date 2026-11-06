# Changelog

Todas as mudanças relevantes do INET Palantir ficam registradas aqui.

O formato segue o [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/) e o
projeto usa [Versionamento Semântico](https://semver.org/lang/pt-BR/). O roadmap
de versões está em [docs/roadmap.md](docs/roadmap.md).

Categorias, conforme o tipo do commit:

- **Funcionalidades** (`feat`)
- **Correções** (`fix`)
- **Refatorações** (`refactor`)
- **Outros** (`docs`, `build`, `test`, `chore`), quando relevante

Cada entrada cita a tarefa da seção 9 de `docs/desenvolvimento.md` (ex.: `M1.4`).

## [Não lançado]

### Funcionalidades

- Binário `palantir` com subcomandos, `--help` e `--version` com versão e
  commit embutidos no build (M0.1).

### Outros

- Esqueleto dos pacotes de `internal/`, Makefile (`build`, `test`, `check`,
  `generate`), golangci-lint v2 e govulncheck fixados no repositório (M0.1).

- Estrutura inicial do repositório: `docs/`, `VERSION`, `CHANGELOG.md`,
  `CONTRIBUTING.md` e roadmap de versões 0.1 → 1.0.
