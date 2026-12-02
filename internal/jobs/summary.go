package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/riverqueue/river"
)

// Summarizer monta e envia o resumo diário (M4.5).
type Summarizer interface {
	Summary(ctx context.Context, until time.Time) error
}

// Summarizing liga o job daily_summary ao serve.
type Summarizing struct {
	Service Summarizer
	// Hour e Minute: schedules.daily_summary, no fuso Loc (o do LXC).
	Hour, Minute int
	Loc          *time.Location
	// Now é o relógio do agendamento; vazio, time.Now. Os testes fixam o
	// instante para não depender da hora em que rodam.
	Now func() time.Time
}

// summaryTimeout é o prazo do resumo (consultas e envio, R12).
const summaryTimeout = 2 * time.Minute

// DailySummaryArgs é o job daily_summary. Day (AAAA-MM-DD no fuso do
// serve) é único: um reinício ou dois serves não mandam o resumo do mesmo
// dia duas vezes.
type DailySummaryArgs struct {
	Day string `json:"day" river:"unique"`
}

// Kind é o nome do job no River.
func (DailySummaryArgs) Kind() string { return "daily_summary" }

// InsertOpts: fila default, poucas tentativas (o Telegram fora volta logo
// ou o resumo do dia seguinte cobre) e um por dia, em qualquer estado.
func (DailySummaryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type summaryWorker struct {
	river.WorkerDefaults[DailySummaryArgs]
	sum *Summarizing
}

func (w *summaryWorker) Work(ctx context.Context, _ *river.Job[DailySummaryArgs]) error {
	if err := w.sum.Service.Summary(ctx, time.Now()); err != nil {
		return fmt.Errorf("resumo diário: %w", err)
	}
	return nil
}

func (w *summaryWorker) Timeout(*river.Job[DailySummaryArgs]) time.Duration { return summaryTimeout }

// dailyAt é a agenda do resumo: todo dia no horário dado, no fuso dado.
type dailyAt struct {
	hour, minute int
	loc          *time.Location
}

// Next devolve o próximo horário depois de t.
func (d dailyAt) Next(t time.Time) time.Time {
	lt := t.In(d.loc)
	next := time.Date(lt.Year(), lt.Month(), lt.Day(), d.hour, d.minute, 0, 0, d.loc)
	if !next.After(lt) {
		next = time.Date(lt.Year(), lt.Month(), lt.Day()+1, d.hour, d.minute, 0, 0, d.loc)
	}
	return next
}

func (s *Summarizing) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

func (s *Summarizing) location() *time.Location {
	if s.Loc == nil {
		return time.Local
	}
	return s.Loc
}

// summaryPeriodic agenda o resumo de cada dia. Também roda ao subir o
// serve: se o horário de hoje já passou (o serve estava fora às 08:00, num
// deploy por exemplo), o resumo do dia sai agora; a unicidade por dia
// impede o segundo envio.
func summaryPeriodic(s *Summarizing) *river.PeriodicJob {
	loc := s.location()
	return river.NewPeriodicJob(dailyAt{hour: s.Hour, minute: s.Minute, loc: loc},
		func() (river.JobArgs, *river.InsertOpts) { return s.argsAt(s.now()) },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// argsAt é o job do dia de now, ou nil antes do horário de hoje (ao subir
// o serve de madrugada, o resumo espera o horário).
func (s *Summarizing) argsAt(now time.Time) (river.JobArgs, *river.InsertOpts) {
	lt := now.In(s.location())
	at := time.Date(lt.Year(), lt.Month(), lt.Day(), s.Hour, s.Minute, 0, 0, s.location())
	if lt.Before(at) {
		return nil, nil
	}
	return DailySummaryArgs{Day: lt.Format(time.DateOnly)}, nil
}
