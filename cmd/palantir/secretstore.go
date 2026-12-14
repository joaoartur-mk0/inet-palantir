package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// defaultMasterKeyPath é onde fica a chave mestra dos segredos no banco
// (ADR 0009). PALANTIR_MASTER_KEY_FILE troca o padrão (ambiente Docker).
const (
	defaultMasterKeyPath = "/etc/inet-palantir/master.key" // #nosec G101 -- caminho do arquivo, não credencial
	masterKeyEnv         = "PALANTIR_MASTER_KEY_FILE"
)

func masterKeyDefault() string { return cmp.Or(os.Getenv(masterKeyEnv), defaultMasterKeyPath) }

// cliUser é o autor das trocas feitas pela linha de comando.
func cliUser() string {
	return "cli:" + cmp.Or(os.Getenv("SUDO_USER"), os.Getenv("USER"), "desconhecido")
}

// secretsBackend é onde os segredos são lidos e gravados: o secrets.yaml
// (config_storage: file) ou o banco, cifrado (database). As ferramentas de
// edição (portal, secret set, set-user) trabalham sobre o documento YAML
// inteiro e gravam pelo backend, que valida a configuração toda antes.
type secretsBackend interface {
	// read devolve o documento atual (vazio se não houver nenhum segredo).
	read(ctx context.Context) ([]byte, error)
	// write valida a configuração inteira com o documento out e só então
	// grava; user é o autor, para o histórico.
	write(ctx context.Context, out []byte, user string) error
	// where diz onde ficam, para as mensagens.
	where() string
}

// fileBackend é o secrets.yaml.
type fileBackend struct{ cfgPath, path string }

func (b fileBackend) read(context.Context) ([]byte, error) {
	raw, _, err := readSecretsFile(b.path)
	return raw, err
}

func (b fileBackend) write(_ context.Context, out []byte, _ string) error {
	return commitSecrets(b.cfgPath, b.path, out)
}

func (b fileBackend) where() string { return b.path }

// dbBackend é a tabela secrets, cifrada com a chave mestra.
type dbBackend struct {
	cfgPath string
	sec     confstore.Secrets
}

func (b dbBackend) read(ctx context.Context) ([]byte, error) {
	doc, err := b.sec.Document(ctx)
	if errors.Is(err, confstore.ErrNoSecrets) {
		return []byte{}, nil
	}
	return doc, err
}

func (b dbBackend) write(ctx context.Context, out []byte, user string) error {
	cfg, keys, err := config.LoadFiles(b.cfgPath, "")
	if err != nil {
		return err
	}
	if err := confstore.LoadSettings(ctx, b.sec.Pool, cfg, keys, slog.New(slog.DiscardHandler)); err != nil {
		return err
	}
	if err := cfg.SetSecretsYAML(out, "do banco"); err != nil {
		return fmt.Errorf("nada foi gravado: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("nada foi gravado; a validação da configuração com a troca falhou: %w", err)
	}
	_, err = b.sec.Save(ctx, out, cmp.Or(user, cliUser()))
	return err
}

func (b dbBackend) where() string { return "banco (cifrado com a chave " + b.sec.Key.ID() + ")" }

// backend abre o armazenamento dos segredos que o config.yaml escolhe. Com
// database, conecta ao banco e lê a chave mestra; close libera a conexão.
func (c *configFlags) backend(ctx context.Context) (b secretsBackend, closeFn func(), err error) {
	file := fileBackend{cfgPath: c.config, path: resolveTarget(c.secrets)}
	if _, err := os.Stat(c.config); errors.Is(err, os.ErrNotExist) {
		// Sem config.yaml (só secret list): o armazenamento é o arquivo.
		return file, func() {}, nil
	}
	cfg, _, err := config.LoadFiles(c.config, "")
	if err != nil {
		return nil, nil, err
	}
	if cfg.Storage != config.StorageDatabase {
		return file, func() {}, nil
	}
	pool, key, err := c.openSecrets(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	return dbBackend{cfgPath: c.config, sec: confstore.Secrets{Pool: pool, Key: key}}, pool.Close, nil
}

// openSecrets conecta ao banco e carrega a chave mestra.
func (c *configFlags) openSecrets(ctx context.Context, cfg *config.Config) (*pgxpool.Pool, *secretbox.Key, error) {
	key, err := secretbox.LoadFile(c.masterKey)
	if err != nil {
		return nil, nil, fmt.Errorf("config_storage: database: %w (gere com palantir secret init-key)", err)
	}
	if err := cfg.ValidateDatabaseURL(); err != nil {
		return nil, nil, err
	}
	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, nil, fmt.Errorf("config_storage: database: %w", err)
	}
	return pool, key, nil
}

// secretInitKey gera a chave mestra se ela não existir; nunca sobrescreve.
func secretInitKey(cf configFlags, stdout io.Writer) error {
	if _, err := os.Stat(cf.masterKey); err == nil {
		return fmt.Errorf("a chave mestra %s já existe; nada foi feito (ela nunca é sobrescrita)", cf.masterKey)
	}
	h, err := secretbox.Generate()
	if err != nil {
		return err
	}
	if err := secretbox.WriteFile(cf.masterKey, h); err != nil {
		return err
	}
	k, err := secretbox.LoadFile(cf.masterKey)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Chave mestra %s criada (id %s, permissão 0600).\n", cf.masterKey, k.ID())
	fmt.Fprintln(stdout, "Guarde uma cópia fora do servidor: sem ela, os segredos do banco não podem ser lidos.")
	return nil
}

// secretRotateKey troca a chave mestra: gera a nova em <chave>.new, recifra
// todos os segredos do banco numa transação e só então põe a nova no lugar,
// guardando a anterior como <chave>.old-<data>. Se o banco falhar, nada
// muda e a .new é apagada.
func secretRotateKey(ctx context.Context, cf configFlags, stdout io.Writer) error {
	cfg, _, err := config.LoadFiles(cf.config, "")
	if err != nil {
		return err
	}
	if cfg.Storage != config.StorageDatabase {
		return errors.New("rotate-key só vale com config_storage: database (com file, os segredos ficam no secrets.yaml)")
	}
	ctx, cancel := context.WithTimeout(ctx, loadDBTimeout)
	defer cancel()
	pool, old, err := cf.openSecrets(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()

	newPath := cf.masterKey + ".new"
	h, err := secretbox.Generate()
	if err != nil {
		return err
	}
	if err := secretbox.WriteFile(newPath, h); err != nil {
		return fmt.Errorf("%w (uma rotação anterior ficou pela metade? confira %s)", err, newPath)
	}
	next, err := secretbox.LoadFile(newPath)
	if err != nil {
		_ = os.Remove(newPath)
		return err
	}
	// A chave nova fica com o mesmo dono da anterior: rodando como root, o
	// serviço (usuário palantir) continua conseguindo lê-la.
	if err := sameOwner(cf.masterKey, newPath); err != nil {
		_ = os.Remove(newPath)
		return err
	}
	n, err := confstore.Secrets{Pool: pool, Key: old}.Rotate(ctx, next, cliUser())
	if err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("nada foi trocado: %w", err)
	}
	oldPath := cf.masterKey + ".old-" + time.Now().UTC().Format("20060102T150405Z")
	if err := os.Rename(cf.masterKey, oldPath); err != nil {
		return fmt.Errorf("os segredos já estão com a chave nova (%s), mas não foi possível guardar a anterior: %w; mova %s para %s à mão", next.ID(), err, newPath, cf.masterKey)
	}
	if err := os.Rename(newPath, cf.masterKey); err != nil {
		return fmt.Errorf("os segredos já estão com a chave nova (%s), mas ela ficou em %s: %w; mova-a para %s à mão", next.ID(), newPath, err, cf.masterKey)
	}
	fmt.Fprintf(stdout, "%d segredos recifrados com a chave %s (a anterior, %s, ficou em %s).\n", n, next.ID(), old.ID(), oldPath)
	fmt.Fprintln(stdout, "Guarde uma cópia da chave nova fora do servidor, reinicie o serviço e apague a anterior depois de conferir.")
	return nil
}

// sameOwner dá a dst o dono e o grupo de src.
func sameOwner(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("chave mestra: %w", err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if err := os.Lchown(dst, int(sys.Uid), int(sys.Gid)); err != nil {
		return fmt.Errorf("chave mestra nova: não foi possível dar a ela o dono da anterior: %w", err)
	}
	return nil
}
