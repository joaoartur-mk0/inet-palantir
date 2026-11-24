package notify

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

const tokenBot = "123456:token-do-bot-que-nunca-pode-vazar"

func TestTelegramEnviaAoChat(t *testing.T) {
	var path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	t.Cleanup(srv.Close)
	n := NewTelegram(srv.URL, config.NewSecret(tokenBot), "-100")
	require.NoError(t, n.Send(t.Context(), Message{Text: "SW-TESTE-01 provisionado"}, model.Apply))
	assert.Equal(t, "/bot"+tokenBot+"/sendMessage", path)
	assert.Equal(t, "-100", body["chat_id"])
	assert.Equal(t, "SW-TESTE-01 provisionado", body["text"])
}

func TestR10_TelegramNaoMostraOTokenNoErro(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized ` + strings.TrimPrefix(r.URL.Path, "/bot") + `"}`))
	}))
	t.Cleanup(srv.Close)
	n := NewTelegram(srv.URL, config.NewSecret(tokenBot), "-100")
	err := n.Send(t.Context(), Message{Text: "x"}, model.Apply)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 401: Unauthorized")
	assert.NotContains(t, err.Error(), "token-do-bot")

	// Falha de rede: o erro do http.Client traz a URL inteira.
	srv.Close()
	err = n.Send(t.Context(), Message{Text: "x"}, model.Apply)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "token-do-bot")
}

func TestTelegramCortaTextoLongo(t *testing.T) {
	var text string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		text, _ = body["text"].(string)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, NewTelegram(srv.URL, config.NewSecret(tokenBot), "-1").Send(t.Context(), Message{Text: strings.Repeat("á", 5000)}, model.Apply))
	assert.Len(t, []rune(text), maxText)
}

func TestModoLogNaoEnvia(t *testing.T) {
	var buf bytes.Buffer
	n := New(config.Telegram{Mode: config.TelegramLog}, config.NewSecret(tokenBot), slog.New(slog.NewJSONHandler(&buf, nil)))
	require.NoError(t, n.Send(t.Context(), Message{Text: "aviso"}, model.Apply))
	assert.Contains(t, buf.String(), "aviso")
	assert.NotContains(t, buf.String(), "token-do-bot")
	_, isTelegram := New(config.Telegram{Mode: config.TelegramSend, ChatID: "-1"}, config.NewSecret(tokenBot), nil).(*Telegram)
	assert.True(t, isTelegram)
}

func TestR2_TelegramDryRunNaoEnvia(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	t.Cleanup(srv.Close)
	require.NoError(t, NewTelegram(srv.URL, config.NewSecret(tokenBot), "-1").Send(t.Context(), Message{Text: "x"}, model.DryRun))
	assert.Zero(t, calls)
}
