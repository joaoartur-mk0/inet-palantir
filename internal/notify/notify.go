package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// Message é um aviso, em português.
type Message struct {
	Text string
}

// Notifier envia avisos (desenvolvimento.md, seção 4.3). Enviar ao
// Telegram é gravar fora do Palantir: recebe o Mode, e em dry-run não envia
// (R2).
type Notifier interface {
	Send(ctx context.Context, m Message, mode model.Mode) error
}

// New escolhe o notificador por telegram.mode: send manda ao Telegram; log
// (padrão) só registra no log.
func New(cfg config.Telegram, token config.Secret, log *slog.Logger) Notifier {
	if cfg.Mode == config.TelegramSend {
		return NewTelegram(TelegramAPI, token, cfg.ChatID)
	}
	return Log{Log: log}
}

// Log registra o aviso no log em vez de enviar (telegram.mode: log).
type Log struct{ Log *slog.Logger }

// Send registra a mensagem (também em dry-run: não grava fora).
func (l Log) Send(ctx context.Context, m Message, mode model.Mode) error {
	l.Log.InfoContext(ctx, "aviso (telegram.mode: log)", "mensagem", m.Text, "mode", string(mode))
	return nil
}

// TelegramAPI é a URL da Bot API.
const TelegramAPI = "https://api.telegram.org"

// telegramTimeout limita cada envio.
const telegramTimeout = 15 * time.Second

// maxText é o limite de texto de uma mensagem do Telegram.
const maxText = 4096

// Telegram envia pela Bot API (sendMessage). O token vai no caminho da URL;
// por isso nenhum erro devolvido contém a URL (R10).
type Telegram struct {
	base   string
	token  config.Secret
	chatID string
	hc     *http.Client
}

// NewTelegram cria o notificador; base é TelegramAPI (trocada nos testes).
func NewTelegram(base string, token config.Secret, chatID string) *Telegram {
	return &Telegram{base: strings.TrimRight(base, "/"), token: token, chatID: chatID, hc: &http.Client{Timeout: telegramTimeout}}
}

// Send manda a mensagem ao chat configurado; em dry-run, não chama a API.
func (t *Telegram) Send(ctx context.Context, m Message, mode model.Mode) error {
	if mode != model.Apply {
		return nil
	}
	text := m.Text
	if r := []rune(text); len(r) > maxText {
		text = string(r[:maxText-1]) + "…"
	}
	body, err := json.Marshal(map[string]any{"chat_id": t.chatID, "text": text, "disable_web_page_preview": true})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token.Reveal()+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: requisição inválida")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.hc.Do(req) //nolint:gosec // URL fixa da Bot API (ou a do teste), não vem de entrada externa
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err // sem a URL, que tem o token
		}
		return t.redact(fmt.Errorf("telegram: enviar: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err := json.Unmarshal(raw, &r); err != nil || !r.OK {
		desc := r.Description
		if desc == "" {
			desc = "resposta sem ok"
		}
		return t.redact(fmt.Errorf("telegram: HTTP %d: %s", resp.StatusCode, desc))
	}
	return nil
}

func (t *Telegram) redact(err error) error {
	v := t.token.Reveal()
	if v == "" || !strings.Contains(err.Error(), v) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), v, "[segredo]"))
}
