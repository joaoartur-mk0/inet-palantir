package netdisco

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/httpapi"
)

// Ações de job do Netdisco usadas pelo TopologyRegistry (0.4). O contrato
// não lista as ações e avisa que ação desconhecida é aceita e falha em
// silêncio no backend (docs/apis/netdisco/README.md); estes nomes são os do
// netdisco-do, e o post_provision_check confere a descoberta depois.
const (
	ActionDiscover = "discover"
	ActionDelete   = "delete"
)

// Known informa se o Netdisco conhece o device pelo IP canônico
// (GET /api/v1/object/device/{ip}; 404 = não conhece).
func (c *Client) Known(ctx context.Context, ip netip.Addr) (bool, error) {
	var v map[string]any
	err := c.get(ctx, c.api, httpapi.Path("api", "v1", "object", "device", ip.Unmap().String()), nil, &v)
	if httpapi.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// Job é um pedido à fila do Netdisco.
type Job struct {
	Action string `json:"action"`
	Device string `json:"device,omitempty"`
}

// QueueJob põe um job na fila (POST /api/v1/queue/jobs). Em dry-run, não
// chama a API (R2). Com login, uma chave recusada é renovada e o POST
// repetido; se o Netdisco tiver aceitado o primeiro, o job fica duas vezes
// na fila, o que é inofensivo: um discover repetido só descobre de novo, e
// um delete repetido não acha mais o device.
func (c *Client) QueueJob(ctx context.Context, action string, ip netip.Addr, mode model.Mode) error {
	if !ip.IsValid() {
		return errors.New("netdisco: job sem IP do device")
	}
	if mode != model.Apply {
		return nil
	}
	jobs := []Job{{Action: action, Device: ip.Unmap().String()}}
	return c.withKey(ctx, func(ctx context.Context) error {
		var out any // o contrato não descreve a resposta
		return c.api.Send(ctx, http.MethodPost, "/api/v1/queue/jobs", jobs, &out)
	})
}

// QueuedJob é uma linha de GET /api/v1/queue/jobs.
type QueuedJob struct {
	ID     httpapi.Int `json:"job"`
	Action httpapi.Str `json:"action"`
	Device httpapi.Str `json:"device"`
	Status httpapi.Str `json:"status"`
	Log    httpapi.Str `json:"log"`
}

// Jobs lista os jobs da fila de um device e ação, mais recentes primeiro
// conforme o Netdisco devolve (usado pelo post_provision_check).
func (c *Client) Jobs(ctx context.Context, action string, ip netip.Addr, limit int) ([]QueuedJob, error) {
	var out []QueuedJob
	q := url.Values{"device": {ip.Unmap().String()}, "action": {action}, "limit": {strconv.Itoa(limit)}}
	err := c.get(ctx, c.api, "/api/v1/queue/jobs", q, &out)
	if httpapi.IsNotFound(err) {
		return nil, nil
	}
	return out, err
}
