package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
)

// filaFalsa guarda os devices postos na fila de provisionamento.
type filaFalsa struct {
	mu  sync.Mutex
	ids [][]int
	err error
}

func (f *filaFalsa) queue(_ context.Context, ids []int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, append([]int(nil), ids...))
	if f.err != nil {
		return 0, f.err
	}
	return len(ids), nil
}

func pronto(id int, name, ip string) model.Device {
	return model.Device{Name: name, Status: provision.StatusActive, Platform: "routeros-v7", Tags: []string{model.TagMonitor},
		MgmtIP: netip.MustParseAddr(ip), IDs: model.ExternalIDs{NetBox: id}}
}

func observacoes() []*model.Observation {
	return []*model.Observation{
		{Source: model.OriginLibreNMS, Devices: []model.Device{{Name: "a", MgmtIP: netip.MustParseAddr("10.0.0.1"), IDs: model.ExternalIDs{LibreNMS: 1}}}},
		{Source: model.OriginNetdisco, Devices: []model.Device{{Name: "b", MgmtIP: netip.MustParseAddr("10.0.0.2")}}},
	}
}

func TestR6_SyncProvisionaDeviceCriadoPeloPalantir(t *testing.T) {
	f := &filaFalsa{}
	applied := model.ApplyResult{Created: map[string]int{
		model.RefKey(model.KindDevice, "RB-NOVA"): 30, model.RefKey(model.KindInterface, "RB-NOVA|ether1"): 31,
	}}
	s := syncDevices(t.Context(), f.queue, nil, nil, nil, applied, false, slog.New(slog.DiscardHandler))
	assert.Equal(t, [][]int{{30}}, f.ids, "o webhook do device criado pelo palantir é ignorado: a varredura o provisiona")
	assert.Equal(t, syncSummary{Criados: 1, Enfileirados: 1}, *s)
}

func TestSyncLevaAsDuasFerramentasOQueFalta(t *testing.T) {
	f := &filaFalsa{}
	nb := &model.Intended{Devices: []model.Device{
		pronto(1, "SO-LIBRE", "10.0.0.1"), pronto(2, "SO-ND", "10.0.0.2"), pronto(3, "NENHUMA", "10.0.0.3"),
	}}
	applied := model.ApplyResult{Created: map[string]int{model.RefKey(model.KindDevice, "SO-LIBRE"): 1}}
	s := syncDevices(t.Context(), f.queue, nil, observacoes(), nb, applied, true, slog.New(slog.DiscardHandler))
	assert.Equal(t, [][]int{{1, 2, 3}}, f.ids, "sem repetir o criado que também falta")
	assert.Equal(t, syncSummary{Criados: 1, SoLibreNMS: 1, SoNetdisco: 1, Nenhuma: 1, Enfileirados: 3}, *s)
}

func TestR11_SyncComFonteForaNaoProvisiona(t *testing.T) {
	f := &filaFalsa{}
	nb := &model.Intended{Devices: []model.Device{pronto(1, "SO-LIBRE", "10.0.0.1")}}
	s := syncDevices(t.Context(), f.queue, nil, observacoes(), nb, model.ApplyResult{}, false, slog.New(slog.DiscardHandler))
	assert.Equal(t, syncSummary{}, *s, "ciclo incompleto não sabe o que falta numa ferramenta fora")
	// Só uma das observações (a outra fonte falhou): idem.
	s = syncDevices(t.Context(), f.queue, nil, observacoes()[:1], nb, model.ApplyResult{}, true, slog.New(slog.DiscardHandler))
	assert.Equal(t, syncSummary{}, *s)
	for _, ids := range f.ids {
		assert.Empty(t, ids)
	}
}

func TestSyncComFalhaNaFilaSegueOCiclo(t *testing.T) {
	f := &filaFalsa{err: errors.New("banco fora")}
	applied := model.ApplyResult{Created: map[string]int{model.RefKey(model.KindDevice, "RB-NOVA"): 30}}
	s := syncDevices(t.Context(), f.queue, nil, nil, nil, applied, false, slog.New(slog.DiscardHandler))
	assert.Equal(t, "banco fora", s.Erro)
	assert.Zero(t, s.Enfileirados)
}

func TestSyncQueuePulaPendenciasForaDoSincronizar(t *testing.T) {
	f := &filaFalsa{}
	svc := reconcileService{queue: f.queue, skip: func(context.Context) ([]int32, error) { return []int32{2}, nil }}
	_, err := svc.syncQueue(jobs.ReconcileScheduled)(t.Context(), []int{1, 2, 3})
	require.NoError(t, err)
	_, err = svc.syncQueue(jobs.ReconcileSync)(t.Context(), []int{1, 2, 3})
	require.NoError(t, err)
	assert.Equal(t, [][]int{{1, 3}, {1, 2, 3}}, f.ids, "o agendado não sonda de novo um cadastro recusado; o Sincronizar tenta")

	svc.skip = func(context.Context) ([]int32, error) { return nil, errors.New("banco fora") }
	_, err = svc.syncQueue(jobs.ReconcileEvent)(t.Context(), []int{1})
	require.Error(t, err, "sem saber o que pular, não enfileira")
	assert.Len(t, f.ids, 2)
}

func TestR2_SyncEmDryRunNaoEnvia(t *testing.T) {
	env := ambienteImport(t, false) // o NetBox falso falha o teste se receber gravação
	svc := servicoReconcile(t, env)
	f := &filaFalsa{}
	svc.queue = f.queue
	require.NoError(t, svc.Reconcile(t.Context(), jobs.ReconcileSync))
	assert.Empty(t, *env.writes)
	require.Len(t, env.db.runs, 1)
	assert.Equal(t, "sincronizar", env.db.runs[0].Trigger)
	var sum map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(env.db.runs[0].Summary, &sum))
	assert.Contains(t, sum, "sincronizacao", "o resumo da execução traz a varredura")
	require.Len(t, f.ids, 1, "a varredura roda; o provision_device segue modes.provision")
}

func TestReconcileSemFilaNaoVarre(t *testing.T) {
	env := ambienteImport(t, false)
	require.NoError(t, servicoReconcile(t, env).Reconcile(t.Context(), jobs.ReconcileScheduled))
	require.Len(t, env.db.runs, 1)
	var sum map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(env.db.runs[0].Summary, &sum))
	assert.NotContains(t, sum, "sincronizacao")
}
