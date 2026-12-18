package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
)

// deviceCredentials abre as credenciais por device (ADR 0010). A chave
// mestra é obrigatória mesmo com config_storage: file: sem o arquivo, o
// serve não sobe. Sem files (testes) ou sem caminho, devolve nil e o
// provisionamento bloqueia o LibreNMS com o motivo.
func deviceCredentials(pool *pgxpool.Pool, files *configFlags) (*confstore.DeviceCredentials, error) {
	if files == nil || files.masterKey == "" {
		return nil, nil
	}
	if _, err := os.Stat(files.masterKey); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("a chave mestra %s não existe; as credenciais dos devices são cifradas com ela (ADR 0010): crie-a com palantir secret init-key", files.masterKey)
	}
	key, err := secretbox.LoadFile(files.masterKey)
	if err != nil {
		return nil, fmt.Errorf("credenciais dos devices: %w", err)
	}
	return &confstore.DeviceCredentials{Pool: pool, Key: key}, nil
}

// credSource entrega ao provisionamento a credencial SNMP de cada device e,
// antes, copia os perfis antigos para os devices do cadastro que ainda
// apontam para um (a cópia é idempotente; enquanto houver perfis no
// secrets, um cadastro novo feito com perfil também é copiado).
type credSource struct {
	creds    *confstore.DeviceCredentials
	profiles func() map[string]config.CredentialProfile
	log      *slog.Logger

	mu     sync.Mutex
	warned map[int64]bool
}

func (c *credSource) SNMP(ctx context.Context, netboxID int) (*provision.DeviceSNMP, error) {
	if err := c.copyProfiles(ctx); err != nil {
		return nil, err
	}
	info, err := c.creds.SNMP(ctx, netboxID)
	if err != nil || info == nil {
		return nil, err
	}
	return &provision.DeviceSNMP{Cred: info.Cred, Revision: info.Revision, LibreNMSRevision: info.LibreNMSRevision}, nil
}

func (c *credSource) MarkLibreNMS(ctx context.Context, netboxID int, revision int64) error {
	return c.creds.MarkLibreNMS(ctx, netboxID, revision)
}

func (c *credSource) copyProfiles(ctx context.Context) error {
	profiles := c.profiles()
	if len(profiles) == 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	res, err := c.creds.CopyProfiles(ctx, profiles, "palantir:migracao-perfis")
	if err != nil {
		return fmt.Errorf("copiar perfis de credenciais para os devices: %w", err)
	}
	if res.Copied > 0 {
		c.log.InfoContext(ctx, "perfis de credenciais copiados para os devices do cadastro", "devices", res.Copied)
	}
	if c.warned == nil {
		c.warned = map[int64]bool{}
	}
	for id, name := range res.Missing {
		if c.warned[id] {
			continue
		}
		c.warned[id] = true
		c.log.WarnContext(ctx, "cadastro aponta para perfil de credenciais inexistente; cadastre a credencial no device", "cadastro", id, "perfil", name)
	}
	return nil
}
