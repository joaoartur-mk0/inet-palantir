package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// DBChecker confere que o banco responde e que não há migração pendente do
// Palantir nem do River. Só lê; nunca altera o banco.
type DBChecker struct {
	Pool   *pgxpool.Pool
	Schema *store.SchemaChecker
}

// Name implementa Checker.
func (DBChecker) Name() string { return "database" }

// Check implementa Checker.
func (d DBChecker) Check(ctx context.Context) error {
	if err := d.Pool.Ping(ctx); err != nil {
		return fmt.Errorf("banco inacessível: %w", err)
	}
	if d.Schema == nil {
		return errors.New("verificador de esquema não configurado")
	}
	st, err := d.Schema.Check(ctx)
	if err != nil {
		return err
	}
	if st.HasGap() {
		return fmt.Errorf("migrações do palantir fora de ordem (faltando %v antes de versões já aplicadas); "+
			"exige correção manual, ver docs/tecnico/banco.md", st.PalantirMissing)
	}
	if st.Pending() {
		return fmt.Errorf("migrações pendentes (palantir: %v, river: %v); rode palantir migrate",
			st.PalantirMissing, st.RiverMissing)
	}
	return nil
}

// FuncChecker adapta uma função de checagem (ex.: o Ping autenticado de um
// cliente de API) à interface Checker.
type FuncChecker struct {
	CheckName string
	Fn        func(ctx context.Context) error
}

// Name implementa Checker.
func (f FuncChecker) Name() string { return f.CheckName }

// Check implementa Checker.
func (f FuncChecker) Check(ctx context.Context) error { return f.Fn(ctx) }

// CachedChecker guarda o resultado de outra verificação por TTL, para que
// sondas frequentes no /readyz não virem uma requisição por chamada a cada
// ferramenta externa.
type CachedChecker struct {
	Checker
	TTL time.Duration
	now func() time.Time

	mu  sync.Mutex
	at  time.Time
	err error
	ok  bool // há resultado guardado
}

// NewCachedChecker envolve c com cache de ttl.
func NewCachedChecker(c Checker, ttl time.Duration) *CachedChecker {
	return &CachedChecker{Checker: c, TTL: ttl, now: time.Now}
}

// Check implementa Checker. Uma verificação por vez; quem chega durante
// ela espera e recebe o mesmo resultado.
func (c *CachedChecker) Check(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok && c.now().Sub(c.at) < c.TTL {
		return c.err
	}
	c.err = c.Checker.Check(ctx)
	c.at, c.ok = c.now(), true
	return c.err
}

// HTTPChecker confere que uma ferramenta integrada responde em sua URL base.
// Não envia credenciais nem depende de endpoint específico: qualquer resposta
// HTTP abaixo de 500 conta como acessível. Usado para as ferramentas cujo
// cliente ainda não tem checagem autenticada.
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
