package api

import (
	"context"
	"errors"
	"fmt"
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
// ferramenta externa (R12). A verificação roda com prazo próprio
// (Timeout), sem depender de quem perguntou: quem chega durante uma
// verificação em andamento espera o mesmo resultado ou desiste no próprio
// prazo, e o que fica guardado é sempre a resposta da ferramenta (inclusive
// o timeout dela), nunca o cancelamento de um cliente.
type CachedChecker struct {
	Checker
	TTL     time.Duration
	Timeout time.Duration
	now     func() time.Time

	mu       sync.Mutex
	at       time.Time
	err      error
	ok       bool          // há resultado guardado
	inflight chan struct{} // fechado quando a verificação em andamento termina
}

// NewCachedChecker envolve c com cache de ttl; cada verificação tem
// CheckTimeout.
func NewCachedChecker(c Checker, ttl time.Duration) *CachedChecker {
	return &CachedChecker{Checker: c, TTL: ttl, Timeout: CheckTimeout, now: time.Now}
}

// Check implementa Checker.
func (c *CachedChecker) Check(ctx context.Context) error {
	c.mu.Lock()
	if c.ok && c.now().Sub(c.at) < c.TTL {
		err := c.err
		c.mu.Unlock()
		return err
	}
	wait := c.inflight
	if wait == nil {
		wait = make(chan struct{})
		c.inflight = wait
		// Prazo próprio; os valores do contexto (logs, rastreio) seguem.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.Timeout)
		go func() {
			defer cancel()
			err := c.Checker.Check(cctx)
			c.mu.Lock()
			c.err, c.at, c.ok, c.inflight = err, c.now(), true, nil
			c.mu.Unlock()
			close(wait)
		}()
	}
	c.mu.Unlock()

	select {
	case <-wait:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
