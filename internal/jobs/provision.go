package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
)

// Provisioner aplica a tabela 3.3 a um device (provision.Service).
type Provisioner interface {
	Provision(ctx context.Context, netboxID int, del *provision.Deleted) (provision.Outcome, error)
	Remove(ctx context.Context, netboxID int, del *provision.Deleted) error
}

// Provisioning liga os jobs de provisionamento (0.4) ao serviço.
type Provisioning struct {
	Service Provisioner
	// RemovalGrace é a carência entre desativar e remover (R8).
	RemovalGrace time.Duration
	// Debounce junta os eventos do mesmo device: o provision_device roda
	// depois desse tempo e lê o estado de então do NetBox.
	Debounce time.Duration
}

// DefaultDebounce é a espera padrão do provision_device.
const DefaultDebounce = 30 * time.Second

// activeStates: um job do mesmo device ainda por rodar (ou rodando) impede
// outro; depois de concluído, o próximo evento enfileira de novo. O River
// exige pending, scheduled, available e running.
var activeStates = []rivertype.JobState{
	rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
	rivertype.JobStateRunning, rivertype.JobStateScheduled,
}

// ProvisionDeviceArgs é o job provision_device.
type ProvisionDeviceArgs struct {
	NetBoxID int                `json:"netbox_id" river:"unique"`
	Deleted  *provision.Deleted `json:"deleted,omitempty"`
}

// Kind é o nome do job no River.
func (ProvisionDeviceArgs) Kind() string { return "provision_device" }

// InsertOpts: fila default, até 5 tentativas.
func (ProvisionDeviceArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: maxAttempts}
}

// RemoveDeviceArgs é a remoção agendada para depois da carência (R8).
type RemoveDeviceArgs struct {
	NetBoxID int                `json:"netbox_id" river:"unique"`
	Deleted  *provision.Deleted `json:"deleted,omitempty"`
}

// Kind é o nome do job no River.
func (RemoveDeviceArgs) Kind() string { return "remove_device" }

// InsertOpts: fila default, até 5 tentativas, uma remoção pendente por device.
func (RemoveDeviceArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: maxAttempts,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}}
}

// netboxEventWorker traduz o evento em provision_device. Na 0.4, só
// eventos de device provisionam; os outros ficam registrados e encerram.
type netboxEventWorker struct {
	river.WorkerDefaults[NetboxEventArgs]
	prov *Provisioning
	log  *slog.Logger
}

func (w *netboxEventWorker) Work(ctx context.Context, job *river.Job[NetboxEventArgs]) error {
	a := job.Args
	if a.Model != "dcim.device" {
		w.log.DebugContext(ctx, "evento do netbox sem provisionamento", "model", a.Model, "object_id", a.ObjectID)
		return nil
	}
	args := ProvisionDeviceArgs{NetBoxID: a.ObjectID}
	opts := &river.InsertOpts{ScheduledAt: time.Now().Add(w.prov.Debounce),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}}
	if a.Deleted != nil {
		// O último estado só vem neste evento: não pode ser descartado
		// por um provision_device já agendado sem ele.
		args.Deleted = a.Deleted
		opts.UniqueOpts = river.UniqueOpts{}
	}
	if _, err := river.ClientFromContext[pgx.Tx](ctx).Insert(ctx, args, opts); err != nil {
		return fmt.Errorf("enfileirar provision_device %d: %w", a.ObjectID, err)
	}
	return nil
}

type provisionDeviceWorker struct {
	river.WorkerDefaults[ProvisionDeviceArgs]
	prov *Provisioning
}

func (w *provisionDeviceWorker) Work(ctx context.Context, job *river.Job[ProvisionDeviceArgs]) error {
	out, err := w.prov.Service.Provision(ctx, job.Args.NetBoxID, job.Args.Deleted)
	if out.ScheduleRemoval {
		rm := RemoveDeviceArgs(job.Args)
		if _, ierr := river.ClientFromContext[pgx.Tx](ctx).Insert(ctx, rm, &river.InsertOpts{ScheduledAt: time.Now().Add(w.prov.RemovalGrace)}); ierr != nil {
			return fmt.Errorf("agendar a remoção do device %d: %w", job.Args.NetBoxID, ierr)
		}
	}
	return err
}

type removeDeviceWorker struct {
	river.WorkerDefaults[RemoveDeviceArgs]
	prov *Provisioning
}

func (w *removeDeviceWorker) Work(ctx context.Context, job *river.Job[RemoveDeviceArgs]) error {
	return w.prov.Service.Remove(ctx, job.Args.NetBoxID, job.Args.Deleted)
}

func addProvisionWorkers(workers *river.Workers, prov *Provisioning, log *slog.Logger) int {
	river.AddWorker(workers, &netboxEventWorker{prov: prov, log: log})
	river.AddWorker(workers, &provisionDeviceWorker{prov: prov})
	river.AddWorker(workers, &removeDeviceWorker{prov: prov})
	return 3
}
