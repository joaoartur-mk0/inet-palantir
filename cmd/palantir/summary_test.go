package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/notify"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

type fakeSummaryQ struct{ err error }

func (f fakeSummaryQ) SummaryNewPendingByKind(context.Context, pgtype.Timestamptz) ([]store.SummaryNewPendingByKindRow, error) {
	return []store.SummaryNewPendingByKindRow{{Kind: "import_sem_site", Total: 1}}, f.err
}

func (fakeSummaryQ) SummaryNewPendingSamples(context.Context, store.SummaryNewPendingSamplesParams) ([]store.SummaryNewPendingSamplesRow, error) {
	return []store.SummaryNewPendingSamplesRow{{Kind: "import_sem_site", ObjectKey: "SW-NOVO-01"}}, nil
}

func (fakeSummaryQ) SummaryDecisions(context.Context, pgtype.Timestamptz) ([]store.SummaryDecisionsRow, error) {
	return nil, nil
}
func (fakeSummaryQ) SummaryOpenPending(context.Context) (int32, error) { return 1, nil }
func (fakeSummaryQ) SummaryOpenFindingsByKind(context.Context) ([]store.SummaryOpenFindingsByKindRow, error) {
	return nil, nil
}

func (fakeSummaryQ) SummaryProvisioning(context.Context, pgtype.Timestamptz) ([]store.SummaryProvisioningRow, error) {
	return nil, nil
}
func (fakeSummaryQ) SummaryRuns(context.Context, pgtype.Timestamptz) ([]store.SummaryRunsRow, error) {
	return nil, nil
}

type fakeNotifier struct {
	msgs  []string
	modes []model.Mode
}

func (f *fakeNotifier) Send(_ context.Context, m notify.Message, mode model.Mode) error {
	f.msgs = append(f.msgs, m.Text)
	f.modes = append(f.modes, mode)
	return nil
}

func TestResumoDiarioEnviaPeloNotify(t *testing.T) {
	cfg := config.Defaults()
	cfg.Portal.BaseURL = "https://palantir.example.net"
	n := &fakeNotifier{}
	s := summaryService{cfg: &cfg, q: fakeSummaryQ{}, notifier: n, loc: time.UTC}
	require.NoError(t, s.Summary(t.Context(), time.Now()))
	require.Len(t, n.msgs, 1)
	assert.Contains(t, n.msgs[0], "import_sem_site: 1 (SW-NOVO-01)")
	assert.Contains(t, n.msgs[0], "importação dry-run", "diz que os modos estão em simulação")
	assert.Contains(t, n.msgs[0], "https://palantir.example.net/pendencias")
	assert.Equal(t, []model.Mode{model.Apply}, n.modes, "quem decide o envio é telegram.mode")
}

func TestResumoDiarioComBancoForaNaoEnvia(t *testing.T) {
	cfg := config.Defaults()
	n := &fakeNotifier{}
	s := summaryService{cfg: &cfg, q: fakeSummaryQ{err: errors.New("banco fora")}, notifier: n, loc: time.UTC}
	assert.Error(t, s.Summary(t.Context(), time.Now()))
	assert.Empty(t, n.msgs)
}

func TestR10_ResumoSemSegredo(t *testing.T) {
	cfg := config.Defaults()
	cfg.Secrets.TelegramBotToken = config.NewSecret("123456:token-sentinela")
	cfg.Secrets.NetBoxToken = config.NewSecret("nbt_sentinela.x")
	n := &fakeNotifier{}
	s := summaryService{cfg: &cfg, q: fakeSummaryQ{}, notifier: n, loc: time.UTC}
	require.NoError(t, s.Summary(t.Context(), time.Now()))
	assert.NotContains(t, n.msgs[0], "sentinela")
}

func TestSummarizingUsaOHorarioDaConfig(t *testing.T) {
	cfg := config.Defaults()
	cfg.Schedules.DailySummary = "07:45"
	s := summarizing(newLiveConfig(&cfg, nil, slog.New(slog.DiscardHandler)), nil, slog.New(slog.DiscardHandler))
	require.NotNil(t, s)
	assert.Equal(t, 7, s.Hour)
	assert.Equal(t, 45, s.Minute)
}
