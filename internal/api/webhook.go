package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// WebhookPath é a rota do webhook do NetBox (desenvolvimento.md, seção 6.2).
const WebhookPath = "/api/v1/webhooks/netbox"

// SignatureHeader é o cabeçalho com o HMAC-SHA512 do corpo, em hexadecimal.
const SignatureHeader = "X-Hook-Signature"

// recordTimeout limita a gravação do evento no banco.
const recordTimeout = 10 * time.Second

// maxWebhookBody limita o corpo aceito. O NetBox manda o objeto e os
// snapshots antes e depois da mudança; um device cabe com folga.
const maxWebhookBody = 4 << 20

// Eventos do webhook do NetBox: o corpo padrão traz "created", "updated"
// ou "deleted" (WEBHOOK_EVENT_TYPES do NetBox 4.7.4).
const (
	EventCreated = "created"
	EventUpdated = "updated"
	EventDeleted = "deleted"
)

// WebhookEvent é um webhook aceito: assinatura e origem conferidas.
type WebhookEvent struct {
	RequestID string
	Model     string // dcim.device, dcim.interface...
	Event     string // created, updated, deleted
	ObjectID  int
	Username  string
	// Ignored: o autor é o usuário de serviço do Palantir (R6). O evento é
	// registrado, mas não enfileirado.
	Ignored bool
	// Deleted guarda o que o NetBox mandou do device excluído: depois da
	// exclusão, não há mais de onde ler o IP e o librenms_id.
	Deleted *DeletedDevice
	// DeviceID é o device de um evento de IP (ipam.ipaddress numa
	// interface de device): mudar o IP primário no IPAM não gera evento de
	// device.
	DeviceID int
}

// DeletedDevice é o último estado de um device excluído do NetBox.
type DeletedDevice struct {
	Name       string     `json:"name,omitempty"`
	PrimaryIP  netip.Addr `json:"primary_ip,omitzero"`
	NetdiscoIP netip.Addr `json:"netdisco_ip,omitzero"`
	LibreNMSID int        `json:"librenms_id,omitempty"`
}

// WebhookSink grava o evento e, se não for ignorado, enfileira o job
// netbox_event na mesma transação. dup informa que o mesmo evento já tinha
// sido recebido: nada é gravado nem enfileirado de novo (R3).
type WebhookSink interface {
	Record(ctx context.Context, ev WebhookEvent) (dup bool, err error)
}

// WebhookConfig configura o webhook do NetBox.
type WebhookConfig struct {
	Secret          config.Secret
	Sources         []netip.Prefix // origens aceitas; vazio recusa todas
	ServiceUsername string
	Sink            WebhookSink
	Log             *slog.Logger
}

// RegisterWebhook registra POST /api/v1/webhooks/netbox. A ordem segue a
// seção 6.2: origem e assinatura, registro com deduplicação, filtro do
// usuário de serviço (R6) e enfileiramento. A origem vem de ClientIP: o
// roteador precisa de SetTrustedProxies só com o proxy reverso local.
func RegisterWebhook(r gin.IRoutes, wc WebhookConfig) {
	r.POST(WebhookPath, func(c *gin.Context) { handleWebhook(c, wc) })
}

func handleWebhook(c *gin.Context, wc WebhookConfig) {
	ctx := c.Request.Context()
	reject := func(code int, motivo string, attrs ...any) {
		wc.Log.WarnContext(ctx, "webhook do netbox recusado", append([]any{"motivo", motivo, "origem", c.ClientIP()}, attrs...)...)
		c.AbortWithStatusJSON(code, gin.H{"error": motivo})
	}

	origin, err := netip.ParseAddr(c.ClientIP())
	if err != nil || !slices.ContainsFunc(wc.Sources, func(p netip.Prefix) bool { return p.Contains(origin.Unmap()) }) {
		reject(http.StatusForbidden, "origem não permitida (netbox.webhook_sources)")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxWebhookBody))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			reject(http.StatusRequestEntityTooLarge, "corpo grande demais")
			return
		}
		reject(http.StatusBadRequest, "corpo ilegível")
		return
	}
	if !validSignature(wc.Secret, body, c.GetHeader(SignatureHeader)) {
		reject(http.StatusUnauthorized, "assinatura inválida")
		return
	}

	ev, err := parseWebhook(body)
	if err != nil {
		reject(http.StatusBadRequest, err.Error())
		return
	}
	ev.Ignored = ev.Username == wc.ServiceUsername

	rctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	dup, err := wc.Sink.Record(rctx, ev)
	if err != nil {
		wc.Log.ErrorContext(ctx, "registrar webhook do netbox", "request_id", ev.RequestID, "model", ev.Model, "object_id", ev.ObjectID, "erro", err.Error())
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "falha ao registrar o evento"})
		return
	}
	attrs := []any{"request_id", ev.RequestID, "model", ev.Model, "event", ev.Event, "object_id", ev.ObjectID, "username", ev.Username}
	switch {
	case dup:
		wc.Log.InfoContext(ctx, "webhook do netbox repetido", attrs...)
		c.JSON(http.StatusOK, gin.H{"status": "repetido"})
	case ev.Ignored:
		wc.Log.InfoContext(ctx, "webhook do netbox ignorado: autor é o palantir (R6)", attrs...)
		c.JSON(http.StatusOK, gin.H{"status": "ignorado"})
	default:
		wc.Log.InfoContext(ctx, "webhook do netbox enfileirado", attrs...)
		c.JSON(http.StatusAccepted, gin.H{"status": "enfileirado"})
	}
}

// validSignature confere o HMAC-SHA512 do corpo em tempo constante. Sem
// segredo, nada é aceito.
func validSignature(secret config.Secret, body []byte, header string) bool {
	if secret.IsZero() {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(header))
	if err != nil || len(got) != sha512.Size {
		return false
	}
	mac := hmac.New(sha512.New, []byte(secret.Reveal()))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// webhookBody é o corpo padrão do webhook do NetBox 4.7.4 (sem
// body_template), conferido em extras/webhooks.py da versão instalada:
// event, timestamp, object_type ("dcim.device"), data e, quando o evento
// vem de uma requisição, request com id (UUID) e user (nome do usuário).
type webhookBody struct {
	Event      string          `json:"event"`
	Timestamp  string          `json:"timestamp"`
	ObjectType string          `json:"object_type"`
	Data       json.RawMessage `json:"data"`
	Request    *struct {
		ID   string `json:"id"`
		User string `json:"user"`
	} `json:"request"`
}

// webhookData são os campos de data usados pelo Palantir.
type webhookData struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	// Na ordem do resto do Palantir (netbox.device): primário IPv4, IPv6
	// e o geral, que o NetBox dá como IPv6 quando há os dois.
	PrimaryIP4   *webhookIP                 `json:"primary_ip4"`
	PrimaryIP6   *webhookIP                 `json:"primary_ip6"`
	PrimaryIP    *webhookIP                 `json:"primary_ip"`
	CustomFields map[string]json.RawMessage `json:"custom_fields"`
	// Num evento de IP: o objeto a que ele está atribuído.
	AssignedObjectType string `json:"assigned_object_type"`
	AssignedObject     *struct {
		Device *struct {
			ID int `json:"id"`
		} `json:"device"`
	} `json:"assigned_object"`
}

type webhookIP struct {
	Address string `json:"address"`
}

func parseWebhook(body []byte) (WebhookEvent, error) {
	var b webhookBody
	if err := json.Unmarshal(body, &b); err != nil {
		return WebhookEvent{}, errors.New("corpo não é JSON do webhook do NetBox")
	}
	event, ok := normalizeEvent(b.Event)
	if !ok {
		return WebhookEvent{}, errors.New("event desconhecido (created, updated ou deleted)")
	}
	if !strings.Contains(b.ObjectType, ".") {
		return WebhookEvent{}, errors.New("object_type ausente")
	}
	var d webhookData
	if err := json.Unmarshal(b.Data, &d); err != nil || d.ID <= 0 || d.ID > math.MaxInt32 {
		return WebhookEvent{}, errors.New("data.id ausente")
	}
	ev := WebhookEvent{Model: b.ObjectType, Event: event, ObjectID: d.ID}
	if b.Request != nil {
		ev.RequestID, ev.Username = b.Request.ID, b.Request.User
	}
	if ev.RequestID == "" {
		// Sem requisição (script ou job do NetBox): o instante do evento
		// identifica o reenvio.
		if b.Timestamp == "" {
			return WebhookEvent{}, errors.New("sem request.id nem timestamp")
		}
		ev.RequestID = "sem-requisicao:" + b.Timestamp
	}
	if event == EventDeleted && ev.Model == "dcim.device" {
		ev.Deleted = deletedDevice(d)
	}
	if ev.Model == "ipam.ipaddress" && d.AssignedObjectType == "dcim.interface" && d.AssignedObject != nil && d.AssignedObject.Device != nil {
		if id := d.AssignedObject.Device.ID; id > 0 && id <= math.MaxInt32 {
			ev.DeviceID = id
		}
	}
	return ev, nil
}

func normalizeEvent(e string) (string, bool) {
	switch e {
	case EventCreated, EventUpdated, EventDeleted:
		return e, true
	}
	return "", false
}

func deletedDevice(d webhookData) *DeletedDevice {
	dd := &DeletedDevice{Name: d.Name}
	for _, ip := range []*webhookIP{d.PrimaryIP4, d.PrimaryIP6, d.PrimaryIP} {
		if ip == nil {
			continue
		}
		if p, err := netip.ParsePrefix(ip.Address); err == nil {
			dd.PrimaryIP = p.Addr().Unmap()
			break
		}
	}
	if raw, ok := d.CustomFields["netdisco_ip"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if a, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
				dd.NetdiscoIP = a.Unmap()
			}
		}
	}
	if raw, ok := d.CustomFields["librenms_id"]; ok {
		var id int
		if json.Unmarshal(raw, &id) == nil && id > 0 {
			dd.LibreNMSID = id
		}
	}
	return dd
}
