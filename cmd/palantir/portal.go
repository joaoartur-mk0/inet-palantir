package main

import (
	"fmt"
	"log/slog"
	"net/netip"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// prefixes converte a lista já validada da config; entradas inválidas são
// descartadas (a validação da config já as recusou).
func prefixes(list []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(list))
	for _, s := range list {
		if p, ok := config.ParseSubnet(s); ok {
			out = append(out, p)
		}
	}
	return out
}

// portalAuth monta a autenticação do portal a partir da config (seção 6.3).
func portalAuth(cfg *config.Config, log *slog.Logger) api.AuthConfig {
	return api.AuthConfig{
		Sources:        prefixes(cfg.Portal.Sources),
		TrustedProxies: prefixes(cfg.TrustedProxies),
		UserHeader:     cfg.Portal.Auth.UserHeader,
		Approvers:      cfg.Portal.Auth.ApproverUsers,
		DevUser:        cfg.Portal.Auth.DevUser,
		Log:            log,
	}
}

// registerPortal liga páginas e API interna ao roteador, atrás da
// autenticação. Health e webhook ficam fora deste grupo.
func registerPortal(router *gin.Engine, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	h, err := portal.New(store.New(pool), version, log)
	if err != nil {
		return fmt.Errorf("portal: %w", err)
	}
	h.Register(router.Group("/", api.Authenticate(portalAuth(cfg, log))))
	return nil
}
