package jobs

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

type fakeSummarizer struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeSummarizer) Summary(context.Context, time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return nil
}

func (f *fakeSummarizer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestAgendaDiariaDoResumo(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	d := dailyAt{hour: 8, minute: 0, loc: brt}
	antes := time.Date(2026, 12, 1, 7, 59, 0, 0, brt)
	assert.Equal(t, time.Date(2026, 12, 1, 8, 0, 0, 0, brt), d.Next(antes))
	// No horário exato ou depois: o do dia seguinte.
	assert.Equal(t, time.Date(2026, 12, 2, 8, 0, 0, 0, brt), d.Next(time.Date(2026, 12, 1, 8, 0, 0, 0, brt)))
	// Instante em UTC: o horário vale no fuso do serve.
	assert.Equal(t, time.Date(2026, 12, 2, 8, 0, 0, 0, brt), d.Next(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)))
	// Virada de mês.
	assert.Equal(t, time.Date(2027, 1, 1, 8, 0, 0, 0, brt), d.Next(time.Date(2026, 12, 31, 9, 0, 0, 0, brt)))
}

func TestR3_ResumoUmaVezPorDia(t *testing.T) {
	ctx, pool, _ := novoCliente(t)
	fs := &fakeSummarizer{}
	// Relógio fixo depois do horário: ao subir, o agendamento insere o
	// mesmo dia do teste, e a unicidade também barra essa inserção.
	brt := time.FixedZone("BRT", -3*3600)
	agora := func() time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, brt) }
	c, err := NewClient(pool, config.Defaults().Concurrency, slog.New(slog.DiscardHandler), nil, nil,
		&Summarizing{Service: fs, Hour: 8, Loc: brt, Now: agora})
	require.NoError(t, err)
	for range 2 {
		_, err := c.River.Insert(ctx, DailySummaryArgs{Day: "2026-12-01"}, nil)
		require.NoError(t, err)
	}
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Stop(context.WithoutCancel(ctx)) })
	require.Eventually(t, func() bool { return fs.count() == 1 }, 20*time.Second, 100*time.Millisecond)
	// Depois de concluído, o mesmo dia não volta (reinício do serve).
	res, err := c.River.Insert(ctx, DailySummaryArgs{Day: "2026-12-01"}, nil)
	require.NoError(t, err)
	assert.True(t, res.UniqueSkippedAsDuplicate)
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, 1, fs.count())
}

func TestResumoPerdidoSaiAoSubirOServe(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	s := &Summarizing{Hour: 8, Loc: brt}
	args, _ := s.argsAt(time.Date(2026, 12, 1, 6, 0, 0, 0, brt))
	assert.Nil(t, args, "de madrugada, espera o horário")
	args, _ = s.argsAt(time.Date(2026, 12, 1, 8, 1, 0, 0, brt))
	assert.Equal(t, DailySummaryArgs{Day: "2026-12-01"}, args, "depois do horário (serve fora às 08:00): sai agora")
	args, _ = s.argsAt(time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)) // 22:00 BRT do dia 1
	assert.Equal(t, DailySummaryArgs{Day: "2026-12-01"}, args, "o dia é o do fuso do serve")
}
