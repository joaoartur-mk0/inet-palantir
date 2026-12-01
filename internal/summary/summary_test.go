package summary

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

func dia() Data {
	until := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	return Data{
		Since: until.Add(-24 * time.Hour), Until: until,
		Modes:     Modes{Import: "dry-run", Reconcile: "apply", Provision: "dry-run", Approve: "apply"},
		PortalURL: "https://palantir.example.net/",
		NewByKind: []store.SummaryNewPendingByKindRow{{Kind: "import_sem_site", Total: 4}, {Kind: "provision_failed", Total: 1}},
		Samples: []store.SummaryNewPendingSamplesRow{
			{Kind: "import_sem_site", ObjectKey: "SW-NOVO-01"}, {Kind: "provision_failed", ObjectKey: "netbox-device:42"},
			{Kind: "import_sem_site", ObjectKey: "SW-NOVO-02"}, {Kind: "import_sem_site", ObjectKey: "SW-NOVO-03"},
			{Kind: "import_sem_site", ObjectKey: "SW-NOVO-04"},
		},
		Decisions: []store.SummaryDecisionsRow{
			{Status: "applied", DecidedBy: "chefe", Total: 1}, {Status: "exception", DecidedBy: "chefe", Total: 2},
			{Status: "resolved", DecidedBy: "palantir", Total: 5},
		},
		OpenPending: 12,
		Findings:    []store.SummaryOpenFindingsByKindRow{{Kind: "collect_failed", Total: 2}},
		Provisioning: []store.SummaryProvisioningRow{
			{Target: "librenms", Action: "ensure", Mode: "dry-run", Result: "skipped", Total: 3},
			{Target: "netdisco", Action: "discover", Mode: "apply", Result: "error", Total: 1},
			{Target: "netdisco", Action: "discover", Mode: "apply", Result: "ok", Total: 2},
		},
		Runs: []store.SummaryRunsRow{
			{Trigger: "aprovacao", Mode: "apply", Runs: 1, Changes: 9, Applied: 9},
			{Trigger: "reconcile-agendado", Mode: "apply", Runs: 720, Changes: 14, Applied: 12, Failed: 2},
			{Trigger: "import", Mode: "dry-run", Runs: 1, Changes: 30},
		},
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
	}
	want, err := os.ReadFile(path) // #nosec G304 -- arquivo-ouro do próprio teste
	require.NoError(t, err)
	assert.Equal(t, string(want), got)
}

func TestTextoDoResumo(t *testing.T) {
	loc := time.FixedZone("BRT", -3*3600)
	golden(t, "resumo.golden.txt", Text(dia(), loc))
}

func TestResumoDeDiaSemNovidade(t *testing.T) {
	d := Data{Since: time.Unix(0, 0), Until: time.Unix(86400, 0), Modes: Modes{"dry-run", "dry-run", "dry-run", "dry-run"}, OpenPending: 3}
	txt := Text(d, time.UTC)
	assert.Contains(t, txt, "Pendências: 0 novas, 3 abertas")
	assert.Contains(t, txt, "Nada novo nas últimas 24 h.")
	assert.NotContains(t, txt, "Portal:")
}

func TestResumoGrandeComecaPeloEssencial(t *testing.T) {
	d := dia()
	for range 2000 {
		d.NewByKind = append(d.NewByKind, store.SummaryNewPendingByKindRow{Kind: "import_duplicado", Total: 1})
	}
	// O texto passa de 4096 caracteres; o notify o corta, e o essencial
	// (período, modos, totais) vem primeiro.
	assert.Greater(t, len([]rune(Text(d, time.UTC))), 4096)
	assert.Contains(t, Text(d, time.UTC)[:200], "Modos:")
}

type fakeQ struct{ since pgtype.Timestamptz }

func (f *fakeQ) SummaryNewPendingByKind(_ context.Context, s pgtype.Timestamptz) ([]store.SummaryNewPendingByKindRow, error) {
	f.since = s
	return nil, nil
}

func (f *fakeQ) SummaryNewPendingSamples(context.Context, store.SummaryNewPendingSamplesParams) ([]store.SummaryNewPendingSamplesRow, error) {
	return nil, nil
}

func (f *fakeQ) SummaryDecisions(context.Context, pgtype.Timestamptz) ([]store.SummaryDecisionsRow, error) {
	return nil, nil
}
func (f *fakeQ) SummaryOpenPending(context.Context) (int32, error) { return 7, nil }
func (f *fakeQ) SummaryOpenFindingsByKind(context.Context) ([]store.SummaryOpenFindingsByKindRow, error) {
	return nil, nil
}

func (f *fakeQ) SummaryProvisioning(context.Context, pgtype.Timestamptz) ([]store.SummaryProvisioningRow, error) {
	return nil, nil
}
func (f *fakeQ) SummaryRuns(context.Context, pgtype.Timestamptz) ([]store.SummaryRunsRow, error) {
	return nil, nil
}

func TestCollectUsaAsUltimas24Horas(t *testing.T) {
	q := &fakeQ{}
	until := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	d, err := Collect(t.Context(), q, until, Modes{}, "")
	require.NoError(t, err)
	assert.Equal(t, until.Add(-24*time.Hour), q.since.Time)
	assert.EqualValues(t, 7, d.OpenPending)
}
