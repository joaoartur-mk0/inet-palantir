package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/portal"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// errRestartRequested encerra o serve com erro depois de uma credencial
// trocada no portal: o systemd (Restart=on-failure) sobe o serviço de novo
// e ele lê o secrets.yaml atualizado.
var errRestartRequested = errors.New("reinício pedido pelo portal para usar a credencial nova")

// restartDelay dá tempo de a resposta da troca chegar ao navegador.
const restartDelay = 2 * time.Second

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
		BasicUsers:     basicUsers(cfg),
		Log:            log,
	}
}

// basicUsers são os usuários do login próprio do portal (portal.auth.mode:
// basic), com o hash da senha; nil no modo proxy.
func basicUsers(cfg *config.Config) map[string][]byte {
	if cfg.Portal.Auth.Mode != config.PortalAuthBasic {
		return nil
	}
	out := make(map[string][]byte, len(cfg.Secrets.PortalUsers))
	for name, hash := range cfg.Secrets.PortalUsers {
		out[name] = []byte(hash.Reveal())
	}
	return out
}

// portalDeps é o que a gerência do portal usa do serve.
type portalDeps struct {
	clients *sourceClients
	jc      *jobs.Client
	// files são os arquivos de configuração; nil desliga a troca de
	// credenciais (testes).
	files   *configFlags
	restart func()
}

// registerPortal liga páginas, API interna e gerência ao roteador, atrás
// da autenticação. Health e webhook ficam fora deste grupo.
func registerPortal(router *gin.Engine, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger, d portalDeps) error {
	h, err := portal.New(store.New(pool), version, log)
	if err != nil {
		return fmt.Errorf("portal: %w", err)
	}
	m := &portal.Manage{
		Sources: []portal.SourceCheck{
			{Name: "netbox", Ping: d.clients.netbox.Ping},
			{Name: "netdisco", Ping: d.clients.netdisco.Ping},
			{Name: "librenms", Ping: d.clients.librenms.Ping},
		},
		Verdict:      checkVerdict,
		Reconcile:    d.jc.EnqueueReconcile,
		Sync:         d.jc.EnqueueSync,
		Restart:      d.restart,
		RestartDelay: restartDelay,
		Log:          log,
	}
	if d.files != nil {
		fs := &fileSecrets{config: d.files.config, secrets: d.files.secrets}
		m.Secrets, m.Profiles = fs, fs
	}
	if err := h.EnableManage(m); err != nil {
		return fmt.Errorf("portal: %w", err)
	}
	db := pgImportStore{Queries: store.New(pool), pool: pool}
	approve := func(ctx context.Context, device string, ov map[string]importer.Override, mode model.Mode) (*cycleResult, error) {
		return importCycle(ctx, cfg, log.With("component", "aprovacao", "mode", string(mode)), d.clients, db, cycleOpts{
			mode: mode, devices: []string{device}, startedAt: time.Now(), trigger: triggerApproval,
			skipCSV: true, waitLock: approvalLockWait, overrides: ov})
	}
	h.Decider = newDecisions(cfg.Modes.ApprovePending, db, d.clients.netbox, approve, d.jc.EnqueueProvision, log)
	register := func(ctx context.Context, ip string, extra []portalsrc.Device, mode model.Mode) (*cycleResult, error) {
		return importCycle(ctx, cfg, log.With("component", "cadastro-portal", "mode", string(mode)), d.clients, db, cycleOpts{
			mode: mode, devices: []string{ip}, startedAt: time.Now(), trigger: triggerPortalDevice,
			skipCSV: true, waitLock: approvalLockWait, portalExtra: extra})
	}
	h.Devices = newRegistry(cfg, db, d.clients.netbox, register, log)
	h.Register(router.Group("/", api.Authenticate(portalAuth(cfg, log))))
	return nil
}

// fileSecrets troca credenciais no secrets.yaml com a mesma edição e a
// mesma validação do palantir secret set.
type fileSecrets struct {
	config, secrets string
	mu              sync.Mutex
}

var _ portal.SecretStore = (*fileSecrets)(nil)

func (*fileSecrets) Keys() []string { return config.SecretKeys() }

// Defined e Set leem e gravam arquivos locais pequenos: o ctx só é
// conferido antes de começar (os.ReadFile e a troca não são canceláveis).
func (f *fileSecrets) Defined(ctx context.Context) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, m, err := readSecretsFile(resolveTarget(f.secrets))
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, k := range config.SecretKeys() {
		out[k] = secretState(m, k) == "definida"
	}
	return out, nil
}

func (f *fileSecrets) Set(ctx context.Context, key, value string) error {
	value = normalizeSecret(key, value)
	if value == "" {
		return errors.New("valor vazio")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	path := resolveTarget(f.secrets)
	raw, _, err := readSecretsFile(path)
	if err != nil {
		return err
	}
	out, err := updateSecretText(raw, key, value)
	if err != nil {
		return err
	}
	return commitSecrets(f.config, path, out)
}

// restarter devolve a função que pede o reinício e o canal que o serve
// escuta.
func restarter() (func(), <-chan struct{}) {
	ch := make(chan struct{})
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }, ch
}
