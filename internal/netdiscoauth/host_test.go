package netdiscoauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

const testFile = "/home/netdisco/environments/deployment.yml"

// fakeHost é um servidor SSH em processo que imita o host do Netdisco:
// guarda o arquivo, aceita só os comandos esperados e registra o que rodou.
type fakeHost struct {
	t        *testing.T
	addr     string
	hostKey  ssh.Signer
	mu       sync.Mutex
	file     []byte
	tmp      []byte
	tmpMode  string
	conns    int
	cmds     []string
	restarts int
	hang     string // comando que trava até a conexão cair
	fail     string // comando que sai com 1 e escreve em stderr
}

func newFakeHost(t *testing.T, clientKey ssh.PublicKey) *fakeHost {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hk, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)
	f := &fakeHost{t: t, hostKey: hk}

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "palantir" && string(k.Marshal()) == string(clientKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("chave recusada")
		},
	}
	cfg.AddHostKey(hk)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	f.addr = ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns++
			f.mu.Unlock()
			go f.serve(conn, cfg)
		}
	}()
	return f
}

func (f *fakeHost) serve(conn net.Conn, cfg *ssh.ServerConfig) {
	defer func() { _ = conn.Close() }()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "só session")
			continue
		}
		ch, in, err := nc.Accept()
		if err != nil {
			return
		}
		go f.session(ch, in)
	}
}

func (f *fakeHost) session(ch ssh.Channel, in <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	for req := range in {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		var p struct{ Command string }
		if ssh.Unmarshal(req.Payload, &p) != nil {
			_ = req.Reply(false, nil)
			return
		}
		_ = req.Reply(true, nil)
		stdin, _ := io.ReadAll(ch)
		status := f.exec(p.Command, stdin, ch)
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		return
	}
}

func (f *fakeHost) exec(cmd string, stdin []byte, ch ssh.Channel) uint32 {
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd)
	hang, fail := f.hang, f.fail
	f.mu.Unlock()
	if cmd == hang {
		time.Sleep(5 * time.Second)
		return 0
	}
	if cmd == fail {
		_, _ = ch.Stderr().Write([]byte("cat: permissão negada\n"))
		return 1
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	as := "sudo -n -u netdisco "
	tmp := testFile + ".palantir.tmp"
	switch cmd {
	case as + "cat -- " + testFile:
		_, _ = ch.Write(f.file)
	case as + "touch -- " + tmp:
		if f.tmp == nil {
			f.tmp, f.tmpMode = []byte{}, "644"
		}
	case as + "chmod 600 -- " + tmp:
		f.tmpMode = "600"
	case as + "dd of=" + tmp + " status=none":
		f.tmp = stdin
	case as + "mv -f -- " + tmp + " " + testFile:
		if f.tmpMode != "600" {
			return 1
		}
		f.file, f.tmp = f.tmp, nil
	case "sudo -n systemctl restart netdisco-backend":
		f.restarts++
	default:
		return 127
	}
	return 0
}

// setup devolve a configuração do Palantir apontando para o fakeHost.
func setup(t *testing.T) (*fakeHost, config.NetdiscoDeviceAuth) {
	t.Helper()
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(priv, "")
	require.NoError(t, err)
	keyFile := filepath.Join(dir, "id_ed25519")
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(block), 0o600))
	signer, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)

	f := newFakeHost(t, signer.PublicKey())
	kh := filepath.Join(dir, "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(f.addr)}, f.hostKey.PublicKey())
	require.NoError(t, os.WriteFile(kh, []byte(line+"\n"), 0o600))

	return f, config.NetdiscoDeviceAuth{
		Enabled: true, Host: f.addr, User: "palantir",
		File: testFile, FileOwner: "netdisco",
		KeyFile: keyFile, KnownHosts: kh,
		Service: "netdisco-backend", Timeout: 2 * time.Second, RestartInterval: 10 * time.Minute,
	}
}

func TestHostLeGravaEReinicia(t *testing.T) {
	f, cfg := setup(t)
	f.file = []byte("database:\n  name: netdisco\n")
	h, err := NewHost(cfg)
	require.NoError(t, err)
	ctx := context.Background()

	got, err := h.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, f.file, got)

	novo := []byte("database:\n  name: netdisco\ndevice_auth:\n  - tag: palantir-1\n")
	require.NoError(t, h.Write(ctx, model.Apply, novo))
	require.NoError(t, h.Restart(ctx, model.Apply))

	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, novo, f.file)
	assert.Equal(t, 1, f.restarts)
	// Só os comandos da lista fixa, na ordem.
	assert.Equal(t, h.AllowedCommands(), f.cmds)
}

func TestR2_DeviceAuthEmDryRunNaoGrava(t *testing.T) {
	f, cfg := setup(t)
	f.file = []byte("original\n")
	h, err := NewHost(cfg)
	require.NoError(t, err)

	require.NoError(t, h.Write(context.Background(), model.DryRun, []byte("novo\n")))
	require.NoError(t, h.Restart(context.Background(), model.DryRun))
	require.Error(t, h.Write(context.Background(), model.Mode("talvez"), nil))

	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Zero(t, f.conns, "dry-run não conecta ao host")
	assert.Equal(t, "original\n", string(f.file))
	assert.Zero(t, f.restarts)
}

func TestHostRecusaChaveDeHostDesconhecida(t *testing.T) {
	f, cfg := setup(t)
	_, outra, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s, err := ssh.NewSignerFromKey(outra)
	require.NoError(t, err)
	line := knownhosts.Line([]string{knownhosts.Normalize(f.addr)}, s.PublicKey())
	require.NoError(t, os.WriteFile(cfg.KnownHosts, []byte(line+"\n"), 0o600))

	h, err := NewHost(cfg)
	require.NoError(t, err)
	_, err = h.Read(context.Background())
	require.Error(t, err)
	var ke *knownhosts.KeyError
	assert.ErrorAs(t, err, &ke)
	assert.Empty(t, f.cmds)

	// known_hosts vazio também não conecta.
	require.NoError(t, os.WriteFile(cfg.KnownHosts, nil, 0o600))
	_, err = h.Read(context.Background())
	require.Error(t, err)
	assert.Empty(t, f.cmds)
}

func TestHostRecusaChaveLegivelPorOutros(t *testing.T) {
	f, cfg := setup(t)
	require.NoError(t, os.Chmod(cfg.KeyFile, 0o644))
	h, err := NewHost(cfg)
	require.NoError(t, err)
	_, err = h.Read(context.Background())
	require.ErrorContains(t, err, "use 0600")
	assert.Zero(t, f.conns)
}

func TestR12_TimeoutDoSSH(t *testing.T) {
	t.Run("host mudo", func(t *testing.T) {
		_, cfg := setup(t)
		ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				t.Cleanup(func() { _ = c.Close() })
			}
		}()
		cfg.Host = ln.Addr().String()
		cfg.Timeout = 200 * time.Millisecond
		h, err := NewHost(cfg)
		require.NoError(t, err)
		start := time.Now()
		_, err = h.Read(context.Background())
		require.Error(t, err)
		assert.Less(t, time.Since(start), 2*time.Second)
	})
	t.Run("comando travado", func(t *testing.T) {
		f, cfg := setup(t)
		f.hang = "sudo -n systemctl restart netdisco-backend"
		cfg.Timeout = 300 * time.Millisecond
		h, err := NewHost(cfg)
		require.NoError(t, err)
		start := time.Now()
		err = h.Restart(context.Background(), model.Apply)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), 2*time.Second)
	})
}

func TestHostErroTrazStderr(t *testing.T) {
	f, cfg := setup(t)
	f.fail = "sudo -n -u netdisco cat -- " + testFile
	h, err := NewHost(cfg)
	require.NoError(t, err)
	_, err = h.Read(context.Background())
	require.ErrorContains(t, err, "permissão negada")
}

func TestHostGravacaoFalhaNaoMove(t *testing.T) {
	f, cfg := setup(t)
	f.file = []byte("original\n")
	f.fail = "sudo -n -u netdisco chmod 600 -- " + testFile + ".palantir.tmp"
	h, err := NewHost(cfg)
	require.NoError(t, err)
	require.Error(t, h.Write(context.Background(), model.Apply, []byte("novo\n")))
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, "original\n", string(f.file))
	for _, c := range f.cmds {
		assert.NotContains(t, c, " mv ")
	}
}

func TestNewHostRecusaValorPerigoso(t *testing.T) {
	_, cfg := setup(t)
	for _, mut := range []func(*config.NetdiscoDeviceAuth){
		func(c *config.NetdiscoDeviceAuth) { c.File = "/tmp/a; rm -rf /" },
		func(c *config.NetdiscoDeviceAuth) { c.FileOwner = "netdisco root" },
		func(c *config.NetdiscoDeviceAuth) { c.Service = "x$(id)" },
		func(c *config.NetdiscoDeviceAuth) { c.File = "/home/../etc/shadow" },
		func(c *config.NetdiscoDeviceAuth) { c.Timeout = 0 },
		func(c *config.NetdiscoDeviceAuth) { c.Enabled = false },
	} {
		c := cfg
		mut(&c)
		_, err := NewHost(c)
		assert.Error(t, err)
	}
	h, err := NewHost(cfg)
	require.NoError(t, err)
	for _, c := range h.AllowedCommands() {
		assert.False(t, strings.ContainsAny(c, ";|&$`'\"<>"), c)
	}
}
