package main

import (
	"flag"
	"io"
	"log/slog"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

const (
	defaultConfigPath  = "/etc/inet-palantir/config.yaml"
	defaultSecretsPath = "/etc/inet-palantir/secrets.yaml" //nolint:gosec // caminho do arquivo, não credencial
)

// configFlags registra --config e --secrets no FlagSet do subcomando.
type configFlags struct {
	config  string
	secrets string
}

func (c *configFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.config, "config", defaultConfigPath, "arquivo de configuração")
	fs.StringVar(&c.secrets, "secrets", defaultSecretsPath, "arquivo de segredos (permissão 0600)")
}

func (c *configFlags) load() (*config.Config, error) {
	return config.Load(c.config, c.secrets)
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
