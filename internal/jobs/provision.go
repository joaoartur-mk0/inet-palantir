package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Provisioner aplica a tabela 3.3 a um device (provision.Service).
type Provisioner interface {
	Provision(ctx context.Context, netboxID int, del *provision.Deleted) (provision.Outcome, error)
	// Failed registra que o provisionamento falhou em todas as tentativas.
	Failed(ctx context.Context, netboxID int, cause error) error
	// Remove devolve wait > 0 quando a carência da última desativação
	// ainda não acabou (R8).
	Remove(ctx context.Context, netboxID int, del *provision.Deleted, since time.Time) (wait time.Duration, err error)
	// RecheckIP confere uma troca de IP pendente sem executar a tabela 3.3;
	// pending diz se ela segue aberta.
	RecheckIP(ctx context.Context, netboxID int) (pending bool, err error)
}

// Provisioning liga os jobs de provisionamento (0.4) ao serviço.
type Provisioning struct {
	Service Provisioner
	// RemovalGrace é a carência entre desativar e remover (R8).
	RemovalGrace time.Duration
	// Debounce junta os eventos do mesmo device: o provision_device roda
	// depois desse tempo e lê o estado de então do NetBox.
	Debounce time.Duration
	// PostCheck confere a primeira descoberta (M3.5); nil desliga.
	PostCheck PostChecker
	// PostCheckDelay é a espera entre o cadastro e a conferência.
	PostCheckDelay time.Duration
	// Concurrency e JobTimeout limitam os jobs da fila provision (R12).
	Concurrency int
	JobTimeout  time.Duration
	// Retry liga o provision_retry (M4.11), a cada RetryEvery (zero:
	// DefaultRetryEvery). RetryKinds são as pendências de provisionamento:
	// a marcada como exceção tira o device das tentativas.
	Retry      bool
	RetryEvery time.Duration
	RetryKinds []string
	// DeviceAuth liga o netdisco_auth (M4.18); nil desliga.
	DeviceAuth *DeviceAuth
}

// timeout é o prazo de um job de provisionamento (0 = padrão do River).
func (p *Provisioning) timeout() time.Duration { return p.JobTimeout }

// PostChecker é o post_provision_check (provision.PostCheck).
type PostChecker interface {
	Run(ctx context.Context, netboxID int) error
}

// Esperas padrão (seção 6.1).
const (
	DefaultDebounce       = 30 * time.Second
	DefaultPostCheckDelay = 30 * time.Minute
)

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
	// After é o job do mesmo device que estava rodando quando o evento
	// chegou: ele pode ter lido o NetBox antes da mudança, então um job de
	// acompanhamento roda depois (um por job em execução).
	After int64 `json:"after,omitempty" river:"unique"`
	// Recheck: conferência de uma troca de IP pendente, sem evento do
	// NetBox (no máximo uma agendada por device).
	Recheck bool `json:"recheck,omitempty" river:"unique"`
}

// Kind é o nome do job no River.
func (ProvisionDeviceArgs) Kind() string { return "provision_device" }

// InsertOpts: fila provision, até 5 tentativas.
func (ProvisionDeviceArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueProvision, MaxAttempts: maxAttempts}
}

// RemoveDeviceArgs é a remoção agendada para depois da carência (R8).
type RemoveDeviceArgs struct {
	NetBoxID int `json:"netbox_id" river:"unique"`
	// After é o remove_device que ainda constava rodando quando esta
	// remoção foi agendada (a conclusão do River é assíncrona).
	After int64 `json:"after,omitempty" river:"unique"`
	// Deleted entra na unicidade: a remoção agendada na exclusão, com o
	// último estado, não é descartada por uma agendada antes, sem ele.
	Deleted *provision.Deleted `json:"deleted,omitempty" river:"unique"`
}

// Kind é o nome do job no River.
func (RemoveDeviceArgs) Kind() string { return "remove_device" }

// InsertOpts: fila provision, até 5 tentativas, uma remoção pendente por device.
func (RemoveDeviceArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueProvision, MaxAttempts: maxAttempts,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}}
}

// PostProvisionCheckArgs é o job post_provision_check.
type PostProvisionCheckArgs struct {
	NetBoxID int `json:"netbox_id" river:"unique"`
}

// Kind é o nome do job no River.
func (PostProvisionCheckArgs) Kind() string { return "post_provision_check" }

// InsertOpts: fila provision, até 5 tentativas, uma conferência pendente
// por device.
func (PostProvisionCheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueProvision, MaxAttempts: maxAttempts,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}}
}

// deviceLockClass separa as travas consultivas do provisionamento ("PAL").
const deviceLockClass = 0x50414c

// lockedRetry é a espera de um job cujo device já está sendo provisionado.
const lockedRetry = 10 * time.Second

// lockDevice pega a trava do device numa conexão dedicada, fora do pool
// (como o store.Migrate): o job continua usando o pool, e os jobs com
// trava não esgotam as conexões de que eles e o River precisam. ok é
// falso quando outro job do mesmo device está rodando. release fecha a
// conexão, o que solta a trava mesmo se o unlock falhar.
func lockDevice(ctx context.Context, pool *pgxpool.Pool, netboxID int) (release func(), ok bool, err error) {
	id, err := int32Of(netboxID)
	if err != nil {
		return nil, false, err
	}
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, false, fmt.Errorf("trava do device %d: %w", netboxID, err)
	}
	// Soltar a trava tem prazo próprio: com a conexão presa, o job não
	// segura a vaga da fila além dele.
	closeConn := func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()
		_ = conn.Close(cctx)
	}
	q := store.New(conn)
	locked, err := q.TryLockDevice(ctx, store.TryLockDeviceParams{Class: deviceLockClass, NetboxID: id})
	if err != nil || !locked {
		closeConn()
		return nil, false, err
	}
	return func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()
		_ = q.UnlockDevice(uctx, store.UnlockDeviceParams{Class: deviceLockClass, NetboxID: id})
		closeConn()
	}, true, nil
}

// releaseTimeout limita soltar a trava do device e o rollback do webhook.
const releaseTimeout = 5 * time.Second

func int32Of(n int) (int32, error) {
	if n < 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("id %d fora do intervalo", n)
	}
	return int32(n), nil
}

// netboxEventWorker traduz o evento em provision_device. Na 0.4, só
// eventos de device provisionam; os outros ficam registrados e encerram.
type netboxEventWorker struct {
	river.WorkerDefaults[NetboxEventArgs]
	prov *Provisioning
	rec  *Reconciling
	log  *slog.Logger
}

func (w *netboxEventWorker) Work(ctx context.Context, job *river.Job[NetboxEventArgs]) error {
	a := job.Args
	// Todo evento aceito agenda um reconcile para depois da janela (M4.1);
	// com um já por rodar, o evento entra nele.
	if err := scheduleReconcile(ctx, river.ClientFromContext[pgx.Tx](ctx), w.rec); err != nil {
		return fmt.Errorf("agendar o reconcile do evento: %w", err)
	}
	device := a.ObjectID
	switch {
	case a.Model == "dcim.device":
	case a.Model == "ipam.ipaddress" && a.DeviceID > 0:
		// Um IP mudado no IPAM pode ser o primário do device.
		device = a.DeviceID
		a.Deleted = nil
	default:
		w.log.DebugContext(ctx, "evento do netbox sem provisionamento", "model", a.Model, "object_id", a.ObjectID)
		return nil
	}
	args := ProvisionDeviceArgs{NetBoxID: device}
	opts := &river.InsertOpts{ScheduledAt: time.Now().Add(w.prov.Debounce),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}}
	if a.Deleted != nil {
		// O último estado só vem neste evento: não pode ser descartado
		// por um provision_device já agendado sem ele.
		args.Deleted = a.Deleted
		opts.UniqueOpts = river.UniqueOpts{}
	}
	client := river.ClientFromContext[pgx.Tx](ctx)
	res, err := client.Insert(ctx, args, opts)
	if err != nil {
		return fmt.Errorf("enfileirar provision_device %d: %w", device, err)
	}
	// Um job rodando pode ter lido o NetBox antes da mudança, e um em
	// retryable pode ser descartado ao fim das tentativas: nos dois casos
	// a mudança ganha um job de acompanhamento.
	// O mesmo vale para um job adiado bem além da espera normal (depois
	// das tentativas, de hora em hora): a mudança não espera por ele.
	// O acompanhamento também pode estar adiado (falhou nas tentativas):
	// encadeia, no máximo maxFollowUps vezes.
	for range maxFollowUps {
		if !res.UniqueSkippedAsDuplicate || !stale(res.Job, w.prov.Debounce) {
			return nil
		}
		args.After = res.Job.ID
		if res, err = client.Insert(ctx, args, opts); err != nil {
			return fmt.Errorf("enfileirar provision_device %d depois do job %d: %w", device, args.After, err)
		}
	}
	return nil
}

// maxFollowUps limita a cadeia de jobs de acompanhamento de um evento.
const maxFollowUps = 3

// stale: o job que absorveu o evento pode não aplicá-lo logo (rodando com
// o NetBox já lido, em retryable ou adiado bem além da espera normal).
func stale(j *rivertype.JobRow, debounce time.Duration) bool {
	if j == nil {
		return false
	}
	switch j.State {
	case rivertype.JobStateRunning, rivertype.JobStateRetryable:
		return true
	case rivertype.JobStateScheduled:
		return j.ScheduledAt.After(time.Now().Add(debounce + time.Minute))
	}
	return false
}

type provisionDeviceWorker struct {
	river.WorkerDefaults[ProvisionDeviceArgs]
	prov *Provisioning
	pool *pgxpool.Pool
	log  *slog.Logger
}

func (w *provisionDeviceWorker) Work(ctx context.Context, job *river.Job[ProvisionDeviceArgs]) (err error) {
	release, ok, err := lockDevice(ctx, w.pool, job.Args.NetBoxID)
	if err != nil {
		// Banco com problema: o job se adia em vez de gastar tentativas; a
		// remoção e o último estado de um excluído não podem se perder.
		w.log.WarnContext(ctx, "trava do device indisponível; nova tentativa depois", "netbox_id", job.Args.NetBoxID, "erro", err.Error())
		return river.JobSnooze(lockedRetry)
	}
	if !ok {
		return river.JobSnooze(lockedRetry) // outro job do device rodando
	}
	defer release()
	if job.Args.Recheck {
		return w.recheck(ctx, job)
	}
	out, err := w.prov.Service.Provision(ctx, job.Args.NetBoxID, job.Args.Deleted)
	if err != nil && job.Attempt >= job.MaxAttempts {
		// Última tentativa: o job não é descartado, porque nenhum outro
		// evento do device pode chegar (decommissioning ou exclusão com a
		// ferramenta fora). Tenta de novo a cada hora.
		w.log.WarnContext(ctx, "provisionamento falhou nas tentativas; nova tentativa em 1 h", "netbox_id", job.Args.NetBoxID, "erro", err.Error())
		// Contexto novo: o do job pode ter estourado o prazo.
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()
		if ferr := w.prov.Service.Failed(fctx, job.Args.NetBoxID, err); ferr != nil {
			w.log.ErrorContext(ctx, "pendência do provisionamento não gravada", "netbox_id", job.Args.NetBoxID, "erro", ferr.Error())
		}
		defer func() { err = river.JobSnooze(provision.RemoveRetry) }()
	}
	client := river.ClientFromContext[pgx.Tx](ctx)
	// Os agendamentos usam contexto novo: o do job pode ter estourado o
	// prazo, e a remoção não pode se perder.
	ictx, icancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer icancel()
	// Um device excluído sempre ganha a remoção agendada, mesmo se esta
	// execução falhou: não haverá outro evento dele, e a remoção desativa o
	// que ainda estiver ativo antes de remover (R8).
	if out.ScheduleRemoval || (job.Args.Deleted != nil && err != nil) {
		rm := RemoveDeviceArgs{NetBoxID: job.Args.NetBoxID, Deleted: job.Args.Deleted}
		at := time.Now().Add(w.prov.RemovalGrace)
		if err != nil {
			// A exclusão falhou: a remoção roda já, desativa o que estiver
			// ativo e só remove depois da carência (contada do agendamento).
			at = time.Now().Add(w.prov.Debounce)
		}
		res, ierr := client.Insert(ictx, rm, &river.InsertOpts{ScheduledAt: at})
		if ierr == nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning {
			// Um remove_device que já terminou o trabalho ainda consta
			// rodando: a nova saída ganha a própria remoção.
			rm.After = res.Job.ID
			_, ierr = client.Insert(ictx, rm, &river.InsertOpts{ScheduledAt: at})
		}
		if ierr != nil {
			return errors.Join(err, fmt.Errorf("agendar a remoção do device %d: %w", job.Args.NetBoxID, ierr))
		}
	}
	if out.Recheck {
		if ierr := scheduleRecheck(ictx, client, job); ierr != nil {
			return errors.Join(err, ierr)
		}
	}
	if out.Provisioned && w.prov.PostCheck != nil {
		pc := PostProvisionCheckArgs{NetBoxID: job.Args.NetBoxID}
		if _, ierr := client.Insert(ictx, pc, &river.InsertOpts{ScheduledAt: time.Now().Add(w.prov.PostCheckDelay)}); ierr != nil {
			return errors.Join(err, fmt.Errorf("agendar o post_provision_check do device %d: %w", job.Args.NetBoxID, ierr))
		}
	}
	return err
}

// recheck confere a troca de IP pendente (sem a tabela 3.3, sem cadastro,
// descoberta, aviso nem remoção) e agenda a próxima enquanto ela seguir
// aberta. Ferramenta ou banco fora: adia em vez de descartar, porque nenhum
// evento recomeçaria a conferência.
func (w *provisionDeviceWorker) recheck(ctx context.Context, job *river.Job[ProvisionDeviceArgs]) error {
	pending, err := w.prov.Service.RecheckIP(ctx, job.Args.NetBoxID)
	if err != nil {
		w.log.WarnContext(ctx, "conferência da troca de IP falhou; nova tentativa depois", "netbox_id", job.Args.NetBoxID, "erro", err.Error())
		return river.JobSnooze(provision.RecheckDelay)
	}
	if !pending {
		return nil
	}
	ictx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	return scheduleRecheck(ictx, river.ClientFromContext[pgx.Tx](ctx), job)
}

// scheduleRecheck agenda a conferência da troca de IP para depois de
// RecheckDelay (R12: com intervalo), no máximo uma por device. A troca é
// corrigida à mão nas ferramentas, sem evento do NetBox.
func scheduleRecheck(ctx context.Context, client *river.Client[pgx.Tx], job *river.Job[ProvisionDeviceArgs]) error {
	rc := ProvisionDeviceArgs{NetBoxID: job.Args.NetBoxID, Recheck: true}
	opts := &river.InsertOpts{ScheduledAt: time.Now().Add(provision.RecheckDelay),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}}
	res, err := client.Insert(ctx, rc, opts)
	if err == nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.ID == job.ID {
		// A conferência que está rodando é esta: a próxima vem depois dela.
		rc.After = job.ID
		_, err = client.Insert(ctx, rc, opts)
	}
	if err != nil {
		return fmt.Errorf("agendar a conferência da troca de IP do device %d: %w", job.Args.NetBoxID, err)
	}
	return nil
}

type removeDeviceWorker struct {
	river.WorkerDefaults[RemoveDeviceArgs]
	prov *Provisioning
	pool *pgxpool.Pool
	log  *slog.Logger
}

func (w *removeDeviceWorker) Work(ctx context.Context, job *river.Job[RemoveDeviceArgs]) error {
	release, ok, err := lockDevice(ctx, w.pool, job.Args.NetBoxID)
	if err != nil {
		// Banco com problema: o job se adia em vez de gastar tentativas; a
		// remoção e o último estado de um excluído não podem se perder.
		w.log.WarnContext(ctx, "trava do device indisponível; nova tentativa depois", "netbox_id", job.Args.NetBoxID, "erro", err.Error())
		return river.JobSnooze(lockedRetry)
	}
	if !ok {
		return river.JobSnooze(lockedRetry)
	}
	defer release()
	// A carência sem marco conta de quando a remoção foi agendada.
	wait, err := w.prov.Service.Remove(ctx, job.Args.NetBoxID, job.Args.Deleted, job.CreatedAt)
	if err != nil {
		// Ferramenta ou banco fora: a remoção não pode ser descartada ao
		// fim das tentativas, porque nenhum evento a agenda de novo.
		w.log.WarnContext(ctx, "remoção falhou; nova tentativa em 1 h", "netbox_id", job.Args.NetBoxID, "erro", err.Error())
		return river.JobSnooze(provision.RemoveRetry)
	}
	if wait > 0 {
		// Snooze não gasta tentativa: espera o resto da carência.
		return river.JobSnooze(wait)
	}
	return nil
}

type postProvisionCheckWorker struct {
	river.WorkerDefaults[PostProvisionCheckArgs]
	prov *Provisioning
}

func (w *postProvisionCheckWorker) Work(ctx context.Context, job *river.Job[PostProvisionCheckArgs]) error {
	return w.prov.PostCheck.Run(ctx, job.Args.NetBoxID)
}

// Timeout: prazo de cada job da fila provision (R12).
func (w *provisionDeviceWorker) Timeout(*river.Job[ProvisionDeviceArgs]) time.Duration {
	return w.prov.timeout()
}

// Timeout: prazo de cada job da fila provision (R12).
func (w *removeDeviceWorker) Timeout(*river.Job[RemoveDeviceArgs]) time.Duration {
	return w.prov.timeout()
}

// Timeout: prazo de cada job da fila provision (R12).
func (w *postProvisionCheckWorker) Timeout(*river.Job[PostProvisionCheckArgs]) time.Duration {
	return w.prov.timeout()
}

func addProvisionWorkers(workers *river.Workers, prov *Provisioning, rec *Reconciling, pool *pgxpool.Pool, log *slog.Logger) int {
	river.AddWorker(workers, &netboxEventWorker{prov: prov, rec: rec, log: log})
	river.AddWorker(workers, &provisionDeviceWorker{prov: prov, pool: pool, log: log})
	river.AddWorker(workers, &removeDeviceWorker{prov: prov, pool: pool, log: log})
	n := 3
	if prov.PostCheck != nil {
		river.AddWorker(workers, &postProvisionCheckWorker{prov: prov})
		n++
	}
	if prov.Retry {
		river.AddWorker(workers, &provisionRetryWorker{prov: prov, pool: pool, log: log})
		n++
	}
	if prov.DeviceAuth != nil {
		river.AddWorker(workers, &netdiscoAuthWorker{da: prov.DeviceAuth})
		n++
	}
	return n
}

// EnqueueProvision põe o provision_device do device na fila de novo, a
// pedido de um approver no portal (M4.3). false: já havia um na fila ou
// rodando (o que estava adiado passa a rodar agora). Respeita modes.provision, como qualquer provision_device.
func (c *Client) EnqueueProvision(ctx context.Context, netboxID int) (bool, error) {
	res, err := c.River.Insert(ctx, ProvisionDeviceArgs{NetBoxID: netboxID},
		&river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
	if err != nil {
		return false, fmt.Errorf("enfileirar provision_device %d: %w", netboxID, err)
	}
	if !res.UniqueSkippedAsDuplicate {
		return true, nil
	}
	// Já havia um, possivelmente adiado (de hora em hora depois das
	// tentativas): passa a rodar agora. Um job rodando não é tocado.
	if _, err := c.River.JobRetry(ctx, res.Job.ID); err != nil {
		return false, fmt.Errorf("antecipar provision_device %d: %w", netboxID, err)
	}
	return res.Job.State != rivertype.JobStateRunning, nil
}

// QueueProvisions põe na fila o provision_device de cada device, de dentro
// de um job (a varredura do reconcile, M4.9). Device que já tem um na fila
// ou rodando não ganha outro (R3); a fila provision limita quantos rodam
// ao mesmo tempo (R12). Devolve quantos entraram.
func QueueProvisions(ctx context.Context, ids []int) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return 0, fmt.Errorf("enfileirar provision_device fora de um job: %w", err)
	}
	return queueProvisions(ctx, client, ids)
}

func queueProvisions(ctx context.Context, client *river.Client[pgx.Tx], ids []int) (int, error) {
	n := 0
	for _, id := range ids {
		res, err := client.Insert(ctx, ProvisionDeviceArgs{NetBoxID: id},
			&river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: activeStates}})
		if err != nil {
			return n, fmt.Errorf("enfileirar provision_device %d: %w", id, err)
		}
		if !res.UniqueSkippedAsDuplicate {
			n++
		}
	}
	return n, nil
}
