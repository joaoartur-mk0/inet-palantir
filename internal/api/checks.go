package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// DBChecker confere que o banco responde e que não há migração pendente.
type DBChecker struct {
	Pool *pgxpool.Pool
}

// Name implementa Checker.
func (DBChecker) Name() string { return "database" }

// Check implementa Checker.
func (d DBChecker) Check(ctx context.Context) error {
	if err := d.Pool.Ping(ctx); err != nil {
		return fmt.Errorf("banco inacessível: %w", err)
	}
	pending, err := store.HasPending(ctx, d.Pool)
	if err != nil {
		return err
	}
	if pending {
		return errors.New("há migrações pendentes; rode palantir migrate")
	}
	return nil
}

// HTTPChecker confere que uma ferramenta integrada responde em sua URL base.
// Não envia credenciais nem depende de endpoint específico: qualquer resposta
// HTTP abaixo de 500 conta como acessível. As checagens com endpoint e token
// de cada API entram junto com os clientes (versão 0.2, docs/apis/).
type HTTPChecker struct {
	CheckName string
	URL       string
	Client    *http.Client
}

// Name implementa Checker.
func (h HTTPChecker) Name() string { return h.CheckName }

// Check implementa Checker.
func (h HTTPChecker) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.URL, nil)
	if err != nil {
		return fmt.Errorf("montar requisição: %w", err)
	}
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s inacessível: %w", h.CheckName, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("%s respondeu %d", h.CheckName, resp.StatusCode)
	}
	return nil
}
