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

// Jobs lista os jobs da fila de um device e ação (até limit). O contrato não
// diz a ordem: use LatestJob para o mais recente.
func (c *Client) Jobs(ctx context.Context, action string, ip netip.Addr, limit int) ([]QueuedJob, error) {
	var out []QueuedJob
	q := url.Values{"device": {ip.Unmap().String()}, "action": {action}, "limit": {strconv.Itoa(limit)}}
	err := c.get(ctx, c.api, "/api/v1/queue/jobs", q, &out)
	if httpapi.IsNotFound(err) {
		return nil, nil
	}
	return out, err
}

// HasJob informa se há job do device e ação com o status dado (queued,
// running...): filtrar por status não depende da ordem da lista.
func (c *Client) HasJob(ctx context.Context, action string, ip netip.Addr, status string) (bool, error) {
	var out []QueuedJob
	q := url.Values{"device": {ip.Unmap().String()}, "action": {action}, "status": {status}, "limit": {"1"}}
	err := c.get(ctx, c.api, "/api/v1/queue/jobs", q, &out)
	if httpapi.IsNotFound(err) {
		return false, nil
	}
	return len(out) > 0, err
}

// latestScan é quantos jobs LatestJob lê para achar o mais recente.
const latestScan = 50

// LatestJob devolve o job mais recente (maior id) do device e ação, ou nil.
// O contrato não diz a ordem de GET /api/v1/queue/jobs.
func (c *Client) LatestJob(ctx context.Context, action string, ip netip.Addr) (*QueuedJob, error) {
	jobs, err := c.Jobs(ctx, action, ip, latestScan)
	if err != nil || len(jobs) == 0 {
		return nil, err
	}
	latest := &jobs[0]
	for i := range jobs {
		if jobs[i].ID > latest.ID {
			latest = &jobs[i]
		}
	}
	return latest, nil
}
