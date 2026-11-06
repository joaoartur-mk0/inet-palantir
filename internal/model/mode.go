package model

import "fmt"

// Mode define se uma gravação fora do Palantir (NetBox, LibreNMS, Netdisco)
// é apenas simulada ou aplicada de fato (R2).
type Mode string

const (
	// DryRun registra o que seria feito e não chama a API externa.
	DryRun Mode = "dry-run"
	// Apply grava de fato no sistema externo.
	Apply Mode = "apply"
)

// Validate devolve erro se o modo não for dry-run nem apply.
func (m Mode) Validate() error {
	switch m {
	case DryRun, Apply:
		return nil
	default:
		return fmt.Errorf("modo %q inválido: use %q ou %q", string(m), DryRun, Apply)
	}
}
