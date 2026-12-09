# Imagem só para testes locais (docs/operacao/ambiente-local.md).
# Não é publicada nem usada em produção, que roda em LXC (ADR 0002).

# Imagens base fixadas pelo digest: o build não muda sem um commit.
FROM docker.io/library/golang:1.26-bookworm@sha256:ea47ee45f1284d60f9cc09cb2c3bb4f508c256b640bd8bb30342ff13d1adcb52 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=desconhecido
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/palantir ./cmd/palantir

# Debian 12, o mesmo do LXC de produção.
FROM docker.io/library/debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git graphviz \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*
RUN useradd --system --uid 10001 --home-dir /var/lib/inet-palantir --create-home palantir
COPY --from=build /out/palantir /usr/local/bin/palantir
# Fixtures anonimizados servidos pelo palantir fakeserver (testdata/README.md).
COPY testdata/netdisco /usr/share/inet-palantir/fixtures/netdisco
COPY testdata/librenms /usr/share/inet-palantir/fixtures/librenms
USER palantir
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/palantir"]
CMD ["serve", "--config", "/etc/inet-palantir/config.yaml", "--secrets", "/etc/inet-palantir/secrets.yaml"]
