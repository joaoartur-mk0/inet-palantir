package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Options diz onde e como gravar o histórico.
type Options struct {
	Dir         string
	AuthorName  string
	AuthorEmail string
	// Git é o binário do git (padrão: git no PATH).
	Git string
}

// Result é o que Save fez.
type Result struct {
	Committed bool
	Summary   Summary
}

// Save grava a árvore em o.Dir (cria o repositório na primeira vez) e faz
// um commit só se algo mudou (R3): um ciclo sem mudança não gera commit.
// O git roda com argumentos fixos, sem a configuração do sistema nem a do
// usuário, e para quando ctx vence.
func Save(ctx context.Context, o Options, snap Snapshot, runID int64) (Result, error) {
	if err := o.prepare(ctx); err != nil {
		return Result{}, err
	}
	root, err := os.OpenRoot(o.Dir)
	if err != nil {
		return Result{}, fmt.Errorf("abrir %s: %w", o.Dir, err)
	}
	defer root.Close()
	old, err := readTree(ctx, root)
	if err != nil {
		return Result{}, err
	}
	sum := Diff(old, snap)
	if err := writeTree(ctx, root, old, snap); err != nil {
		return Result{}, err
	}
	if _, err := o.git(ctx, "add", "-A", "--", "."); err != nil {
		return Result{}, err
	}
	status, err := o.git(ctx, "status", "--porcelain")
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(status) == "" {
		return Result{Summary: sum}, nil
	}
	if _, err := o.git(ctx, "commit", "-q", "--no-verify", "-m", sum.Message(runID)); err != nil {
		return Result{}, err
	}
	return Result{Committed: true, Summary: sum}, nil
}

// gitignore deixa o repositório só com os arquivos do histórico: um arquivo
// estranho no diretório nunca vai para o Git (R10).
const gitignore = "/*\n!/.gitignore\n!/" + DevicesDir + "/\n!/" + LinksFile + "\n!/" + VLANsFile + "\n"

// staleLock: idade a partir da qual um index.lock é resto de um git morto
// (o ciclo segura a trava de ciclo, então nenhum git nosso roda junto).
const staleLock = 2 * time.Minute

// prepare deixa o.Dir pronto: cria o repositório num diretório novo ou
// vazio (recusa um diretório com outros arquivos), tira um index.lock
// abandonado e volta a árvore ao último commit, para um ciclo que falhou no
// meio não deixar mudança fora do resumo.
func (o Options) prepare(ctx context.Context) error {
	if err := os.MkdirAll(o.Dir, 0o750); err != nil {
		return fmt.Errorf("criar %s: %w", o.Dir, err)
	}
	gitDir := filepath.Join(o.Dir, ".git")
	if _, err := os.Stat(gitDir); errors.Is(err, fs.ErrNotExist) {
		entries, err := os.ReadDir(o.Dir)
		if err != nil {
			return fmt.Errorf("ler %s: %w", o.Dir, err)
		}
		if len(entries) > 0 {
			return fmt.Errorf("history.dir %s não está vazio e não é um repositório do histórico: use um diretório só para ele", o.Dir)
		}
		if _, err := o.git(ctx, "init", "-q", "-b", "main"); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("ler %s: %w", o.Dir, err)
	}
	lock := filepath.Join(gitDir, "index.lock")
	if st, err := os.Stat(lock); err == nil && time.Since(st.ModTime()) > staleLock {
		if err := os.Remove(lock); err != nil {
			return fmt.Errorf("apagar o index.lock abandonado: %w", err)
		}
	}
	if err := os.WriteFile(filepath.Join(o.Dir, ".gitignore"), []byte(gitignore), 0o600); err != nil {
		return fmt.Errorf("gravar .gitignore: %w", err)
	}
	if _, err := o.git(ctx, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		if _, err := o.git(ctx, "reset", "-q", "--hard", "HEAD"); err != nil {
			return err
		}
		// reset volta o .gitignore do commit; o atual vale.
		if err := os.WriteFile(filepath.Join(o.Dir, ".gitignore"), []byte(gitignore), 0o600); err != nil {
			return fmt.Errorf("gravar .gitignore: %w", err)
		}
	}
	if _, err := o.git(ctx, "clean", "-fdq", "--", DevicesDir, LinksFile, VLANsFile); err != nil {
		return err
	}
	return nil
}

func (o Options) git(ctx context.Context, args ...string) (string, error) {
	bin := o.Git
	if bin == "" {
		bin = "git"
	}
	full := append([]string{"-C", o.Dir,
		"-c", "user.name=" + o.AuthorName, "-c", "user.email=" + o.AuthorEmail, "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.CommandContext(ctx, bin, full...) // #nosec G204 -- binário e argumentos fixos; só o diretório e o autor vêm da configuração
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

// readTree lê os arquivos que o histórico gerencia. Tudo passa por
// os.Root: um link simbólico não leva para fora do diretório.
func readTree(ctx context.Context, root *os.Root) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, f := range []string{LinksFile, VLANsFile} {
		raw, err := root.ReadFile(f)
		if err == nil {
			out[f] = raw
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("ler %s: %w", f, err)
		}
	}
	err := fs.WalkDir(root.FS(), DevicesDir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == DevicesDir {
			return fs.SkipDir
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".yaml") {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := root.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = raw
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("ler o histórico: %w", err)
	}
	return out, nil
}

// writeTree troca a árvore anterior (old) pela nova: grava os arquivos
// novos e apaga os de devices que sumiram, menos os mantidos (snap.Keep).
func writeTree(ctx context.Context, root *os.Root, old map[string][]byte, snap Snapshot) error {
	keep := map[string]bool{}
	for _, k := range snap.Keep {
		keep[k] = true
	}
	for p := range old {
		if _, ok := snap.Files[p]; ok || !strings.HasPrefix(p, DevicesDir+"/") || keep[path.Base(p)] {
			continue
		}
		if err := root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("apagar %s: %w", p, err)
		}
		_ = root.Remove(path.Dir(p)) // diretório do site, se ficou vazio
	}
	for p, raw := range snap.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if bytes.Equal(old[p], raw) {
			continue
		}
		if err := root.MkdirAll(path.Dir(p), 0o750); err != nil {
			return fmt.Errorf("criar %s: %w", path.Dir(p), err)
		}
		if err := root.WriteFile(p, raw, 0o600); err != nil {
			return fmt.Errorf("gravar %s: %w", p, err)
		}
	}
	return nil
}
