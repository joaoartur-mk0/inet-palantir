package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
)

const (
	defaultConfigPath  = "/etc/inet-palantir/config.yaml"
	defaultSecretsPath = "/etc/inet-palantir/secrets.yaml" // #nosec G101 -- caminho do arquivo, não credencial
)

// configFlags registra --config e --secrets no FlagSet do subcomando.
type configFlags struct {
	config    string
	secrets   string
	masterKey string
}

func (c *configFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.config, "config", defaultConfigPath, "arquivo de configuração")
	fs.StringVar(&c.secrets, "secrets", defaultSecretsPath, "arquivo de segredos (permissão 0600); com config_storage: database, só importado na primeira carga")
	fs.StringVar(&c.masterKey, "master-key", masterKeyDefault(), "chave mestra dos segredos no banco (config_storage: database; permissão 0600)")
}

// loadDBTimeout limita a leitura das configurações no banco na subida.
const loadDBTimeout = 30 * time.Second

// load lê a configuração. Com config_storage: database, os grupos de
// configuração vêm do banco (M4.10, ADR 0009), semeados do config.yaml na
// primeira vez; o banco precisa estar migrado (palantir migrate).
func (c *configFlags) load(ctx context.Context) (*config.Config, error) {
	cfg, keys, err := config.LoadFiles(c.config, "")
	if err != nil {
		return nil, err
	}
	if cfg.Storage == config.StorageDatabase {
		if err := c.loadFromDatabase(ctx, cfg, keys); err != nil {
			return nil, err
		}
	} else if err := cfg.LoadSecretsFile(c.secrets); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// loadFromDatabase aplica a cfg o que fica no banco: os grupos de
// configuração e os segredos, decifrados com a chave mestra. Na primeira
// carga, os dois são semeados dos arquivos.
func (c *configFlags) loadFromDatabase(ctx context.Context, cfg *config.Config, keys []string) error {
	ctx, cancel := context.WithTimeout(ctx, loadDBTimeout)
	defer cancel()
	pool, key, err := c.openSecrets(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	log := newLogger(os.Stderr, cfg.Env)
	if err := confstore.LoadSettings(ctx, pool, cfg, keys, log); err != nil {
		return fmt.Errorf("config_storage: database: %w (o banco está migrado? palantir migrate)", err)
	}
	if err := confstore.LoadSecrets(ctx, confstore.Secrets{Pool: pool, Key: key}, cfg, resolveTarget(c.secrets), log); err != nil {
		return fmt.Errorf("config_storage: database: %w", err)
	}
	return nil
}

// usageError é erro de uso (flag inválida, argumento a mais): código de
// saída 2, como em docs/tecnico/cli.md.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// parseFlags lê as flags e recusa argumentos posicionais, que nenhum
// subcomando aceita (um caminho solto seria ignorado em silêncio).
func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err}
	}
	if fs.NArg() > 0 {
		return usageError{fmt.Errorf("argumento inesperado %q (use as flags; veja --help)", fs.Arg(0))}
	}
	return nil
}

// newFlagSet cria o FlagSet de um subcomando com a ajuda escrita em out.
func newFlagSet(name string, out io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("palantir "+name, flag.ContinueOnError)
	fs.SetOutput(out)
	return fs
}

// newLogger cria o logger JSON do processo (log/slog). Segredos são redigidos
// pelo próprio tipo config.Secret (R10).
func newLogger(w io.Writer, env string) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, nil)).With("app", "palantir", "version", version, "env", env)
}
