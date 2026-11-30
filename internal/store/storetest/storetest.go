// Package storetest sobe um PostgreSQL 16 descartável (testcontainers) para
// testes de banco. Um contêiner por pacote de teste; cada chamada a NewDB
// cria um banco novo e vazio, isolando os testes entre si.
//
// Sem Docker disponível, os testes que usam este pacote são pulados com aviso,
// a menos que RequireDockerEnv esteja definida (o CI define): aí a falta de
// Docker é falha, para um CI verde nunca esconder os testes de banco.
package storetest

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // driver "pgx" usado pela espera wait.ForSQL
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const image = "postgres:16-alpine"

// RequireDockerEnv, quando definida, faz a falta de Docker reprovar o teste
// em vez de pulá-lo.
const RequireDockerEnv = "PALANTIR_REQUIRE_DOCKER"

var (
	once     sync.Once
	adminURL string
	startErr error
	seq      atomic.Int64
)

// NewDB devolve a URL de um banco vazio, exclusivo do teste. O contêiner é
// removido pelo testcontainers ao fim do processo de teste.
func NewDB(t *testing.T) string {
	t.Helper()
	if os.Getenv(RequireDockerEnv) == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	once.Do(func() { adminURL, startErr = start() })
	if startErr != nil {
		t.Fatalf("subir postgres de teste: %v", startErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	name := fmt.Sprintf("teste_%d_%d", time.Now().UnixNano(), seq.Add(1))
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("conectar ao postgres de teste: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	// CREATE DATABASE não aceita parâmetro; o nome é gerado aqui e sanitizado.
	// nosemgrep: pgx-sqli
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("criar banco de teste: %v", err)
	}

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("url do postgres de teste: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

func start() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Credencial descartável do contêiner de teste, não é segredo real.
	const user, pass, db = "palantir", "teste", "palantir"
	// Espera por SQL em vez de log: com Podman e log em journald o
	// testcontainers não consegue ler o log do contêiner.
	ready := wait.ForSQL("5432/tcp", "pgx", func(host string, port network.Port) string {
		return fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable", user, pass, net.JoinHostPort(host, port.Port()), db)
	}).WithStartupTimeout(time.Minute)
	var ctr *postgres.PostgresContainer
	var err error
	for attempt := 1; ; attempt++ {
		ctr, err = postgres.Run(ctx, image,
			postgres.WithDatabase(db),
			postgres.WithUsername(user),
			postgres.WithPassword(pass),
			testcontainers.WithWaitStrategy(ready),
		)
		// O reaper (Ryuk) é reaproveitado entre os pacotes de teste da
		// mesma execução; se o do pacote anterior está sendo removido quando
		// este começa, a criação falha. Tenta de novo, com intervalo, e só
		// por esse motivo.
		if err == nil || attempt == reaperAttempts || !strings.Contains(err.Error(), "reaper") {
			break
		}
		time.Sleep(reaperRetry)
	}
	if err != nil {
		return "", err
	}
	return ctr.ConnectionString(ctx, "sslmode=disable")
}

// Novas tentativas de subir o PostgreSQL quando o reaper do pacote anterior
// ainda está sendo removido.
const (
	reaperAttempts = 3
	reaperRetry    = 5 * time.Second
)
