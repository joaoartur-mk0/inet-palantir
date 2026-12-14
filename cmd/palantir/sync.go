package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
)

// queueProvisions põe o provision_device dos devices na fila e devolve
// quantos entraram (jobs.QueueProvisions, dentro do job reconcile).
type queueProvisions func(ctx context.Context, ids []int) (int, error)

// observeInventory grava no inventário de provisionamento (M4.11) a
// situação que o ciclo completo vê de cada device do NetBox.
type observeInventory func(ctx context.Context, nb []model.Device, libre, netdisco *model.Observation) error

// syncSummary é o que a varredura do ciclo fez (M4.9), no resumo da
// execução (import_runs.summary, chave "sincronizacao").
type syncSummary struct {
	// Criados: devices criados pelo próprio ciclo, cujo webhook é ignorado
	// (R6); vão todos para o provisionamento.
	Criados int `json:"criados"`
	// SoLibreNMS e SoNetdisco: devices do NetBox prontos (R7) que faltam
	// numa das ferramentas; Nenhuma: nas duas.
	SoLibreNMS int `json:"so_librenms"`
	SoNetdisco int `json:"so_netdisco"`
	Nenhuma    int `json:"em_nenhuma"`
	// Enfileirados: provision_device novos (os já na fila não contam).
	Enfileirados int    `json:"enfileirados"`
	Erro         string `json:"erro,omitempty"`
}

// syncDevices é a varredura do fim do ciclo (M4.9): os devices que o ciclo
// criou e os do NetBox que faltam no LibreNMS ou no Netdisco ganham o
// provision_device, que cadastra, vincula ou pede descoberta conforme
// modes.provision (R2). Só o ciclo completo compara com as ferramentas:
// com uma fonte fora não se sabe o que falta nela (R11). Falha ao
// enfileirar fica no resumo e no log; o ciclo segue.
func syncDevices(ctx context.Context, queue queueProvisions, inv observeInventory, obs []*model.Observation, nb *model.Intended,
	applied model.ApplyResult, complete bool, log *slog.Logger) *syncSummary {
	var s syncSummary
	var ids []int
	for k, id := range applied.Created {
		if strings.HasPrefix(k, model.RefKey(model.KindDevice, "")) && id > 0 {
			ids = append(ids, id)
			s.Criados++
		}
	}
	if complete && nb != nil {
		var libre, nd *model.Observation
		for _, o := range obs {
			switch o.Source {
			case model.OriginLibreNMS:
				libre = o
			case model.OriginNetdisco:
				nd = o
			}
		}
		if libre != nil && nd != nil && inv != nil {
			if err := inv(ctx, nb.Devices, libre, nd); err != nil {
				// Derivado: o próximo ciclo refaz.
				log.WarnContext(ctx, "inventário de provisionamento não atualizado", "erro", err.Error())
			}
		}
		if libre != nil && nd != nil {
			for _, m := range provision.Sweep(nb.Devices, libre, nd) {
				switch {
				case m.LibreNMS && m.Netdisco:
					s.Nenhuma++
				case m.Netdisco:
					s.SoLibreNMS++
				default:
					s.SoNetdisco++
				}
				ids = append(ids, m.NetBoxID)
			}
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	n, err := queue(ctx, ids)
	s.Enfileirados = n
	if err != nil {
		s.Erro = err.Error()
		log.WarnContext(ctx, "sincronização: provisionamento não enfileirado", "erro", err.Error(), "enfileirados", n)
	} else if len(ids) > 0 {
		log.InfoContext(ctx, "sincronização: provisionamento enfileirado", "criados", s.Criados, "so_librenms", s.SoLibreNMS,
			"so_netdisco", s.SoNetdisco, "em_nenhuma", s.Nenhuma, "enfileirados", n)
	}
	return &s
}
