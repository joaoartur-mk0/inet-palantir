package api

import (
	"context"
	"errors"
	"fmt"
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
// ferramenta externa. Erro causado pelo cancelamento da requisição de quem
// perguntou não é guardado (timeout é), e quem espera a verificação em andamento
// respeita o próprio prazo.
type CachedChecker struct {
	Checker
	TTL time.Duration
	now func() time.Time

	lock chan struct{} // uma verificação por vez
	at   time.Time
	err  error
	ok   bool // há resultado guardado
}

// NewCachedChecker envolve c com cache de ttl.
func NewCachedChecker(c Checker, ttl time.Duration) *CachedChecker {
	return &CachedChecker{Checker: c, TTL: ttl, now: time.Now, lock: make(chan struct{}, 1)}
}

// Check implementa Checker.
func (c *CachedChecker) Check(ctx context.Context) error {
	select {
	case c.lock <- struct{}{}:
		defer func() { <-c.lock }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if c.ok && c.now().Sub(c.at) < c.TTL {
		return c.err
	}
	err := c.Checker.Check(ctx)
	if errors.Is(ctx.Err(), context.Canceled) {
		return err // quem perguntou desistiu: não diz nada sobre a ferramenta
	}
	// Prazo vencido é resultado: a ferramenta não respondeu a tempo, e é
	// justamente o caso em que o cache poupa novas tentativas.
	c.err, c.at, c.ok = err, c.now(), true
	return err
}
