package netdiscoauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// maxFileSize limita o deployment.yml lido do host.
const maxFileSize = 1 << 20

// safeArg aceita só argumentos sem significado para o shell: os comandos
// remotos são montados com os valores da configuração (já validados), e
// esta é a segunda barreira.
var safeArg = regexp.MustCompile(`^[A-Za-z0-9@._/-]+$`)

// Host acessa o deployment.yml do Netdisco por SSH (ADR 0011). Só roda os
// comandos fixos abaixo, cada operação numa conexão própria com prazo de
// cfg.Timeout (R12). Lê e troca o arquivo como o usuário do Netdisco
// (sudo -u) e reinicia o backend com sudo restrito a esse comando.
type Host struct {
	cfg config.NetdiscoDeviceAuth
}

// NewHost devolve o acesso ao host do Netdisco. A configuração precisa
// estar ligada e validada.
func NewHost(cfg config.NetdiscoDeviceAuth) (*Host, error) {
	if !cfg.Enabled {
		return nil, errors.New("netdisco.device_auth desligado")
	}
	for _, v := range []string{cfg.User, cfg.FileOwner, cfg.File, cfg.Service} {
		if !safeArg.MatchString(v) || strings.Contains(v, "..") {
			return nil, fmt.Errorf("netdisco.device_auth: valor %q não permitido em comando remoto", v)
		}
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("netdisco.device_auth.timeout: deve ser maior que zero (R12)")
	}
	return &Host{cfg: cfg}, nil
}

func (h *Host) tmpFile() string { return h.cfg.File + ".palantir.tmp" }

// Comandos permitidos. A instalação no host do Netdisco libera no sudo
// exatamente estas linhas (docs/operacao/deploy-lxc.md).
func (h *Host) readCmd() string {
	return "sudo -n -u " + h.cfg.FileOwner + " cat -- " + h.cfg.File
}

func (h *Host) writeCmds() []string {
	as := "sudo -n -u " + h.cfg.FileOwner + " "
	tmp := h.tmpFile()
	return []string{
		as + "touch -- " + tmp,
		as + "chmod 600 -- " + tmp,
		as + "dd of=" + tmp + " status=none",
		as + "mv -f -- " + tmp + " " + h.cfg.File,
	}
}

func (h *Host) restartCmd() string {
	return "sudo -n systemctl restart " + h.cfg.Service
}

// AllowedCommands lista os comandos que o Palantir roda no host, na ordem
// de uso (para a documentação e os testes).
func (h *Host) AllowedCommands() []string {
	out := []string{h.readCmd()}
	out = append(out, h.writeCmds()...)
	return append(out, h.restartCmd())
}

// Read devolve o deployment.yml atual. Só lê; roda em qualquer modo.
func (h *Host) Read(ctx context.Context) ([]byte, error) {
	var out []byte
	err := h.session(ctx, func(c *ssh.Client) error {
		var err error
		out, err = run(c, h.readCmd(), nil, maxFileSize)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("ler o deployment.yml do netdisco: %w", err)
	}
	return out, nil
}

// Write troca o deployment.yml por data, com permissão 0600 do usuário do
// Netdisco: grava uma cópia temporária e a move sobre o arquivo. Em dry-run
// não conecta (R2).
func (h *Host) Write(ctx context.Context, mode model.Mode, data []byte) error {
	if err := mode.Validate(); err != nil {
		return err
	}
	if mode != model.Apply {
		return nil
	}
	err := h.session(ctx, func(c *ssh.Client) error {
		for _, cmd := range h.writeCmds() {
			var in []byte
			if strings.Contains(cmd, " dd ") {
				in = data
			}
			if _, err := run(c, cmd, in, 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("gravar o deployment.yml do netdisco: %w", err)
	}
	return nil
}

// Restart reinicia o backend do Netdisco para ele ler o device_auth novo.
// Em dry-run não conecta (R2).
func (h *Host) Restart(ctx context.Context, mode model.Mode) error {
	if err := mode.Validate(); err != nil {
		return err
	}
	if mode != model.Apply {
		return nil
	}
	err := h.session(ctx, func(c *ssh.Client) error {
		_, err := run(c, h.restartCmd(), nil, 0)
		return err
	})
	if err != nil {
		return fmt.Errorf("reiniciar %s no host do netdisco: %w", h.cfg.Service, err)
	}
	return nil
}

// session abre uma conexão com prazo de cfg.Timeout (conexão e comandos),
// roda fn e fecha. A chave do host precisa estar no known_hosts.
func (h *Host) session(ctx context.Context, fn func(*ssh.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, h.cfg.Timeout)
	defer cancel()

	addr := h.cfg.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "22")
	}
	hostKey, err := knownhosts.New(h.cfg.KnownHosts)
	if err != nil {
		return fmt.Errorf("ler known_hosts: %w", err)
	}
	signer, err := loadKey(h.cfg.KeyFile)
	if err != nil {
		return err
	}
	clientCfg := &ssh.ClientConfig{
		User:            h.cfg.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKey,
		Timeout:         h.cfg.Timeout,
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("conectar a %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	// Cancelamento do contexto derruba a conexão (e os comandos em curso).
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	c, chans, reqs, err := ssh.NewClientConn(conn, addr, clientCfg)
	if err != nil {
		return wrapCtx(ctx, fmt.Errorf("ssh com %s: %w", addr, err))
	}
	client := ssh.NewClient(c, chans, reqs)
	defer func() { _ = client.Close() }()
	return wrapCtx(ctx, fn(client))
}

// wrapCtx troca o erro de rede pelo do prazo quando o contexto acabou.
func wrapCtx(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("%w (%w)", err, ctx.Err())
	}
	return err
}

// loadKey lê a chave privada; recusa arquivo legível por outros (R10).
func loadKey(path string) (ssh.Signer, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("chave ssh do netdisco: %w", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("chave ssh do netdisco %s: permissão %o, use 0600", path, st.Mode().Perm())
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- caminho da configuração, validado
	if err != nil {
		return nil, fmt.Errorf("chave ssh do netdisco: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("chave ssh do netdisco %s: %w", path, err)
	}
	return signer, nil
}

// run roda um comando numa sessão. stdout acima de limit (0 = descarta)
// é erro; stderr entra no erro, cortado.
func run(c *ssh.Client, cmd string, stdin []byte, limit int64) ([]byte, error) {
	s, err := c.NewSession()
	if err != nil {
		return nil, fmt.Errorf("abrir sessão: %w", err)
	}
	defer func() { _ = s.Close() }()
	if stdin != nil {
		s.Stdin = bytes.NewReader(stdin)
	}
	var stdout bytes.Buffer
	var stderr limitedBuffer
	stderr.max = 512
	if limit > 0 {
		s.Stdout = &limitedBuffer{buf: &stdout, max: int(limit) + 1}
	} else {
		s.Stdout = io.Discard
	}
	s.Stderr = &stderr
	start := time.Now()
	err = s.Run(cmd)
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("%q falhou em %s: %w: %s", firstWords(cmd), time.Since(start).Round(time.Millisecond), err, msg)
		}
		return nil, fmt.Errorf("%q falhou: %w", firstWords(cmd), err)
	}
	if limit > 0 && int64(stdout.Len()) > limit {
		return nil, fmt.Errorf("%q: saída maior que %d bytes", firstWords(cmd), limit)
	}
	return stdout.Bytes(), nil
}

// firstWords resume o comando para mensagens de erro.
func firstWords(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) > 6 {
		f = f[:6]
	}
	return strings.Join(f, " ")
}

// limitedBuffer guarda até max bytes e descarta o resto sem erro, para
// que o comando remoto não trave.
type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf == nil {
		l.buf = &bytes.Buffer{}
	}
	if room := l.max - l.buf.Len(); room > 0 {
		l.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	if l.buf == nil {
		return ""
	}
	return l.buf.String()
}
