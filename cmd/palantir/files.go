package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Troca atômica dos arquivos de configuração (palantir setup e palantir
// secret): o conteúdo novo vai para um temporário no mesmo diretório, é
// validado por quem chama e só então substitui o atual, com o dono e o
// grupo dele. Configuração inválida nunca fica no lugar.

// resolveTarget devolve o arquivo de destino de path: se path for um
// symlink, o arquivo para onde ele aponta, para o link continuar valendo.
func resolveTarget(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	// Link (ou cadeia de links) para um arquivo que ainda não existe: o
	// destino é o fim da cadeia. Limite de saltos contra laço de links.
	for range 40 {
		target, err := os.Readlink(path)
		if err != nil {
			return path
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	return path
}

// writeTemp grava data num temporário ao lado de target, com permissão perm.
// Quem chama remove o temporário se não chegar a usar commitTemp.
func writeTemp(target string, data []byte, perm os.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*")
	if err != nil {
		return "", fmt.Errorf("gravar %s: %w", target, err)
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Chmod(perm), f.Sync(), f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("gravar %s: %w", target, err)
	}
	return f.Name(), nil
}

// commitTemp coloca tmp no lugar de target, com o dono e o grupo de target
// se ele existir (o install.sh deixa secrets.yaml do usuário palantir e
// config.yaml do grupo palantir, e o serviço precisa continuar lendo).
func commitTemp(tmp, target string) error {
	if err := keepOwner(tmp, target); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return fmt.Errorf("gravar %s: %w", target, err)
	}
	return nil
}

// keepOwner dá a tmp o dono e o grupo de current, se current existir.
func keepOwner(tmp, current string) error {
	st, err := os.Stat(current)
	if err != nil {
		return nil //nolint:nilerr // arquivo novo: fica com o dono de quem roda
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if err := os.Lchown(tmp, int(sys.Uid), int(sys.Gid)); err != nil {
		return fmt.Errorf("manter dono de %s: %w", current, err)
	}
	return nil
}
