// Package migrations embute no binário as migrações SQL do Palantir (goose).
// Nunca edite uma migração já aplicada; crie uma nova.
package migrations

import "embed"

// FS contém os arquivos *.sql desta pasta.
//
//go:embed *.sql
var FS embed.FS
