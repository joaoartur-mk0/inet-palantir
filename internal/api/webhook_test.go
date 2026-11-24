package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

const segredoWebhook = "segredo-do-webhook-de-teste"

type fakeSink struct {
	mu   sync.Mutex
	seen map[string]bool
	got  []WebhookEvent
	err  error
}

func (f *fakeSink) Record(_ context.Context, ev WebhookEvent) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	key := ev.RequestID + "|" + ev.Model + "|" + ev.Event
	if f.seen[key] {
		return true, nil
	}
	f.seen[key] = true
	f.got = append(f.got, ev)
	return false, nil
}

func sign(body string) string {
	mac := hmac.New(sha512.New, []byte(segredoWebhook))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

type webhookEnv struct {
	r    *gin.Engine
	sink *fakeSink
	log  *bytes.Buffer
}

func newWebhookEnv(t *testing.T) webhookEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies([]string{"127.0.0.1"}))
	sink := &fakeSink{seen: map[string]bool{}}
	var buf bytes.Buffer
	RegisterWebhook(r, WebhookConfig{
		Secret:          config.NewSecret(segredoWebhook),
		Sources:         []netip.Prefix{netip.MustParsePrefix("10.0.0.5/32"), netip.MustParsePrefix("2001:db8::/64")},
		ServiceUsername: "palantir",
		Sink:            sink,
		Log:             slog.New(slog.NewJSONHandler(&buf, nil)),
	})
	return webhookEnv{r: r, sink: sink, log: &buf}
}

func (e webhookEnv) post(t *testing.T, remote, body, sig string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, WebhookPath, strings.NewReader(body))
	req.RemoteAddr = remote
	req.Header.Set("Content-Type", "application/json")
	if sig != "" {
		req.Header.Set(SignatureHeader, sig)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

// evento é o corpo padrão do webhook do NetBox 4.7.4 (extras/webhooks.py).
func evento(event, user string) string {
	return `{"event":"` + event + `","timestamp":"2026-11-23T10:00:00Z","object_type":"dcim.device",` +
		`"data":{"id":42,"name":"SW-TESTE-01","primary_ip":{"id":7,"address":"192.0.2.10/24"},"custom_fields":{"librenms_id":15}},` +
		`"request":{"id":"9c1e7f2a-0000-4000-8000-000000000001","path":"/api/dcim/devices/42/","method":"PATCH","GET":{},"user":"` + user + `"},` +
		`"snapshots":{"prechange":null,"postchange":{}}}`
}

func TestWebhookEnfileiraEventoValido(t *testing.T) {
	e := newWebhookEnv(t)
	body := evento("updated", "noc")
	w := e.post(t, "10.0.0.5:5555", body, sign(body))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	require.Len(t, e.sink.got, 1)
	ev := e.sink.got[0]
	assert.Equal(t, WebhookEvent{RequestID: "9c1e7f2a-0000-4000-8000-000000000001", Model: "dcim.device", Event: EventUpdated, ObjectID: 42, Username: "noc"}, ev)
}

func TestR6_WebhookDoUsuarioDeServicoIgnorado(t *testing.T) {
	e := newWebhookEnv(t)
	body := evento("updated", "palantir")
	w := e.post(t, "10.0.0.5:5555", body, sign(body))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "ignorado")
	require.Len(t, e.sink.got, 1, "registrado para auditoria")
	assert.True(t, e.sink.got[0].Ignored, "não é enfileirado")
}

func TestWebhookRequestIDRepetidoNaoReprocessa(t *testing.T) {
	e := newWebhookEnv(t)
	body := evento("created", "noc")
	require.Equal(t, http.StatusAccepted, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
	w := e.post(t, "10.0.0.5:1", body, sign(body))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "repetido")
	assert.Len(t, e.sink.got, 1)
}

func TestWebhookAssinaturaInvalida(t *testing.T) {
	e := newWebhookEnv(t)
	body := evento("updated", "noc")
	outro := hmac.New(sha512.New, []byte("outro-segredo"))
	outro.Write([]byte(body))
	for nome, sig := range map[string]string{
		"ausente":        "",
		"não hex":        "zz",
		"curta":          "abcd",
		"outro segredo":  hex.EncodeToString(outro.Sum(nil)),
		"corpo alterado": sign(body + " "),
	} {
		w := e.post(t, "10.0.0.5:1", body, sig)
		assert.Equal(t, http.StatusUnauthorized, w.Code, nome)
	}
	assert.Empty(t, e.sink.got)
	assert.NotContains(t, e.log.String(), segredoWebhook, "R10")
	assert.NotContains(t, e.log.String(), "SW-TESTE-01", "payload não vai para o log")
}

func TestWebhookSemSegredoRecusaTudo(t *testing.T) {
	assert.False(t, validSignature(config.Secret{}, []byte("x"), sign("x")))
}

func TestWebhookOrigemForaDaLista(t *testing.T) {
	e := newWebhookEnv(t)
	body := evento("updated", "noc")
	assert.Equal(t, http.StatusForbidden, e.post(t, "10.0.0.6:1", body, sign(body)).Code)
	// X-Forwarded-For só vale vindo do proxy confiável.
	assert.Equal(t, http.StatusForbidden, e.post(t, "10.0.0.6:1", body, sign(body), "X-Forwarded-For", "10.0.0.5").Code)
	assert.Equal(t, http.StatusAccepted, e.post(t, "127.0.0.1:1", body, sign(body), "X-Forwarded-For", "10.0.0.5").Code)
	// IPv6 em sub-rede e IPv4 mapeado em IPv6.
	body2 := strings.Replace(body, "0001\"", "0002\"", 1)
	assert.Equal(t, http.StatusAccepted, e.post(t, "[2001:db8::9]:1", body2, sign(body2)).Code)
	body3 := strings.Replace(body, "0001\"", "0003\"", 1)
	assert.Equal(t, http.StatusAccepted, e.post(t, "[::ffff:10.0.0.5]:1", body3, sign(body3)).Code)
	assert.Len(t, e.sink.got, 3)
}

func TestWebhookSemOrigensRecusaTudo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	sink := &fakeSink{seen: map[string]bool{}}
	RegisterWebhook(r, WebhookConfig{Secret: config.NewSecret(segredoWebhook), ServiceUsername: "palantir", Sink: sink, Log: slog.New(slog.DiscardHandler)})
	body := evento("updated", "noc")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, WebhookPath, strings.NewReader(body))
	req.RemoteAddr = "10.0.0.5:1"
	req.Header.Set(SignatureHeader, sign(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestWebhookCorpoInvalido(t *testing.T) {
	e := newWebhookEnv(t)
	for nome, body := range map[string]string{
		"não json":        "x",
		"evento":          strings.Replace(evento("updated", "noc"), `"updated"`, `"job_started"`, 1),
		"sem object_type": strings.Replace(evento("updated", "noc"), `"dcim.device"`, `""`, 1),
		"sem data.id":     strings.Replace(evento("updated", "noc"), `"id":42,`, ``, 1),
	} {
		assert.Equal(t, http.StatusBadRequest, e.post(t, "10.0.0.5:1", body, sign(body)).Code, nome)
	}
	assert.Empty(t, e.sink.got)
}

func TestWebhookCorpoGrandeDemais(t *testing.T) {
	e := newWebhookEnv(t)
	body := `{"x":"` + strings.Repeat("a", maxWebhookBody) + `"}`
	assert.Equal(t, http.StatusRequestEntityTooLarge, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
}

func TestWebhookDeviceExcluidoGuardaUltimoEstado(t *testing.T) {
	e := newWebhookEnv(t)
	body := evento("deleted", "noc")
	require.Equal(t, http.StatusAccepted, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
	require.Len(t, e.sink.got, 1)
	ev := e.sink.got[0]
	assert.Equal(t, EventDeleted, ev.Event)
	require.NotNil(t, ev.Deleted)
	assert.Equal(t, DeletedDevice{Name: "SW-TESTE-01", PrimaryIP: netip.MustParseAddr("192.0.2.10"), LibreNMSID: 15}, *ev.Deleted)
}

func TestWebhookSemRequisicaoUsaOInstante(t *testing.T) {
	e := newWebhookEnv(t)
	body := `{"event":"updated","timestamp":"2026-11-23T10:00:00.123+00:00","object_type":"dcim.device","data":{"id":42}}`
	require.Equal(t, http.StatusAccepted, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
	require.Len(t, e.sink.got, 1)
	assert.Equal(t, "sem-requisicao:2026-11-23T10:00:00.123+00:00", e.sink.got[0].RequestID)
	assert.Empty(t, e.sink.got[0].Username)
	assert.False(t, e.sink.got[0].Ignored, "sem requisição não é do Palantir, que sempre grava pela API")
}

func TestWebhookFalhaAoRegistrar(t *testing.T) {
	e := newWebhookEnv(t)
	e.sink.err = errors.New("banco fora")
	body := evento("updated", "noc")
	assert.Equal(t, http.StatusInternalServerError, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
}

func TestWebhookExcluidoDualStackENetdiscoIP(t *testing.T) {
	e := newWebhookEnv(t)
	body := `{"event":"deleted","timestamp":"t","object_type":"dcim.device","data":{"id":42,"name":"SW",` +
		`"primary_ip":{"address":"2001:db8::10/64"},"primary_ip4":{"address":"192.0.2.10/24"},"primary_ip6":{"address":"2001:db8::10/64"},` +
		`"custom_fields":{"netdisco_ip":"10.0.0.9","librenms_id":null}},"request":{"id":"r-ds","user":"noc"}}`
	require.Equal(t, http.StatusAccepted, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
	require.Len(t, e.sink.got, 1)
	assert.Equal(t, DeletedDevice{Name: "SW", PrimaryIP: netip.MustParseAddr("192.0.2.10"), NetdiscoIP: netip.MustParseAddr("10.0.0.9")}, *e.sink.got[0].Deleted,
		"IPv4 primeiro, como o resto do Palantir")
}

func TestWebhookDeIPLevaODevice(t *testing.T) {
	e := newWebhookEnv(t)
	body := `{"event":"updated","timestamp":"t","object_type":"ipam.ipaddress","data":{"id":7,"address":"192.0.2.11/24",` +
		`"assigned_object_type":"dcim.interface","assigned_object":{"id":5,"name":"MEth0","device":{"id":42,"name":"SW"}}},"request":{"id":"r-ip","user":"noc"}}`
	require.Equal(t, http.StatusAccepted, e.post(t, "10.0.0.5:1", body, sign(body)).Code)
	require.Len(t, e.sink.got, 1)
	assert.Equal(t, "ipam.ipaddress", e.sink.got[0].Model)
	assert.Equal(t, 42, e.sink.got[0].DeviceID)
}
