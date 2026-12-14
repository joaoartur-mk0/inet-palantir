package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/notify"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/summary"
)

// summaryService monta o resumo diário e o envia pelo notify (M4.5). O
// envio ao Telegram é ligado só por telegram.mode: send; com log (padrão)
// a mensagem vai para o log do serviço.
type summaryService struct {
	cfg *config.Config
	// live, se não for nil, dá os modos vigentes (configuração no banco).
	live     *liveConfig
	q        summary.Querier
	notifier notify.Notifier
	loc      *time.Location
}

var _ jobs.Summarizer = summaryService{}

func summaryModes(cfg *config.Config) summary.Modes {
	return summary.Modes{Import: string(cfg.Modes.Import), Reconcile: string(cfg.Modes.Reconcile),
		Provision: string(cfg.Modes.Provision), Approve: string(cfg.Modes.ApprovePending)}
}

func (s summaryService) text(ctx context.Context, until time.Time) (string, error) {
	cfg := s.cfg
	if s.live != nil {
		cfg = s.live.Refresh(ctx)
	}
	d, err := summary.Collect(ctx, s.q, until, summaryModes(cfg), cfg.Portal.BaseURL)
	if err != nil {
		return "", err
	}
	return summary.Text(d, s.loc), nil
}

// Summary monta o resumo das 24 horas até until e o envia.
func (s summaryService) Summary(ctx context.Context, until time.Time) error {
	txt, err := s.text(ctx, until)
	if err != nil {
		return err
	}
	// O Telegram não é ferramenta da rede: o que liga o envio é
	// telegram.mode (send ou log), não um modes.* (decisão da M4.5).
	if err := s.notifier.Send(ctx, notify.Message{Text: txt}, model.Apply); err != nil {
		return fmt.Errorf("enviar o resumo: %w", err)
	}
	return nil
}

// summarizing liga o job daily_summary do serve.
func summarizing(live *liveConfig, pool *pgxpool.Pool, log *slog.Logger) *jobs.Summarizing {
	cfg := live.Current()
	at, err := time.Parse("15:04", cfg.Schedules.DailySummary)
	if err != nil {
		return nil // config.Validate já recusa; sem horário, sem resumo
	}
	return &jobs.Summarizing{
		Service: summaryService{cfg: cfg, live: live, q: store.New(pool), loc: time.Local,
			notifier: notify.New(cfg.Telegram, cfg.Secrets.TelegramBotToken, log.With("component", "notify"))},
		Hour: at.Hour(), Minute: at.Minute(), Loc: time.Local,
	}
}

// runSummary mostra o resumo das últimas 24 horas e, com --send, o envia
// como o job daily_summary (telegram.mode decide se vai ao Telegram ou ao
// log). Só lê o banco do Palantir.
func runSummary(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("summary", stdout)
	var cf configFlags
	cf.register(fs)
	send := fs.Bool("send", false, "envia o resumo (telegram.mode: send manda ao Telegram; log só registra)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	cfg, err := cf.load(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	s := summaryService{cfg: cfg, q: store.New(pool), loc: time.Local,
		notifier: notify.New(cfg.Telegram, cfg.Secrets.TelegramBotToken, newLogger(stdout, cfg.Env).With("component", "notify"))}
	txt, err := s.text(ctx, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprint(stdout, txt)
	if !*send {
		return nil
	}
	if err := s.notifier.Send(ctx, notify.Message{Text: txt}, model.Apply); err != nil {
		return errors.Join(errors.New("enviar o resumo"), err)
	}
	if cfg.Telegram.Mode == config.TelegramSend {
		fmt.Fprintln(stdout, "\nResumo enviado ao Telegram.")
	} else {
		fmt.Fprintln(stdout, "\ntelegram.mode: log: o resumo foi só registrado no log.")
	}
	return nil
}
