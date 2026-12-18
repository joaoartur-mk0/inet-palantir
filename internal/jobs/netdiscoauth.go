package jobs

import (
	"context"
	"time"

	"github.com/riverqueue/river"
)

// NetdiscoAuthArgs é o job netdisco_auth (M4.18, ADR 0011): mantém o bloco
// do Palantir no device_auth do deployment.yml do Netdisco. Roda a cada
// DeviceAuth.Every; a rodada sem mudança no cadastro não abre SSH.
type NetdiscoAuthArgs struct{}

// Kind é o nome do job no River.
func (NetdiscoAuthArgs) Kind() string { return "netdisco_auth" }

// InsertOpts: fila provision, um por vez; a próxima rodada repete o que
// esta não fez.
func (NetdiscoAuthArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueProvision, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByState: activeStates}}
}

// DeviceAuth liga o netdisco_auth ao serviço.
type DeviceAuth struct {
	// Run faz uma rodada (lê a configuração vigente a cada vez).
	Run func(ctx context.Context) error
	// Every é o intervalo entre rodadas (R12); zero usa
	// DefaultDeviceAuthEvery.
	Every time.Duration
	// Timeout é o prazo da rodada (R12).
	Timeout time.Duration
}

// DefaultDeviceAuthEvery: as mudanças do cadastro chegam ao Netdisco em
// até um minuto, respeitado o intervalo entre reinícios.
const DefaultDeviceAuthEvery = time.Minute

type netdiscoAuthWorker struct {
	river.WorkerDefaults[NetdiscoAuthArgs]
	da *DeviceAuth
}

func (w *netdiscoAuthWorker) Timeout(*river.Job[NetdiscoAuthArgs]) time.Duration {
	return w.da.Timeout
}

func (w *netdiscoAuthWorker) Work(ctx context.Context, _ *river.Job[NetdiscoAuthArgs]) error {
	return w.da.Run(ctx)
}

func deviceAuthPeriodic(da *DeviceAuth) *river.PeriodicJob {
	every := da.Every
	if every <= 0 {
		every = DefaultDeviceAuthEvery
	}
	return river.NewPeriodicJob(river.PeriodicInterval(every),
		func() (river.JobArgs, *river.InsertOpts) { return NetdiscoAuthArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
