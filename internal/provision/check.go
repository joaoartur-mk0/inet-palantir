package provision

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/notify"
)

// Inspection é o que as ferramentas mostram do device depois do cadastro.
type Inspection struct {
	LibreNMSPorts int
	NetdiscoKnown bool
	NetdiscoPorts int
	// DiscoverStatus é o status do último job discover do device no
	// Netdisco (queued, done, error...), vazio se não houver.
	DiscoverStatus string
	// Divergences são as divergências entre as fontes no device (R9).
	Divergences int
	// Unavailable são as fontes que não responderam.
	Unavailable []string
}

// Inspector lê o device nas ferramentas para o post_provision_check.
type Inspector interface {
	Inspect(ctx context.Context, d model.Device, libreID int) (Inspection, error)
}

// Journal escreve no journal do device no NetBox.
type Journal interface {
	Journal(ctx context.Context, deviceID int, kind, msg string, mode model.Mode) error
}

// Tipos de registro no journal.
const (
	journalInfo    = "info"
	journalWarning = "warning"
)

// PostCheck é o post_provision_check (M3.5): confere a primeira descoberta,
// escreve no journal do device e avisa no Telegram.
type PostCheck struct {
	NetBox    NetBox
	Monitor   MonitorRegistry
	Inspector Inspector
	Journal   Journal
	Notifier  notify.Notifier
	Mode      model.Mode
	Log       *slog.Logger
}

// Run confere o device netboxID. Device excluído no meio-tempo: nada a
// conferir.
func (p *PostCheck) Run(ctx context.Context, netboxID int) error {
	d, err := p.NetBox.Device(ctx, netboxID)
	if errors.Is(err, model.ErrUnnamedDevice) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ler o device %d no netbox: %w", netboxID, err)
	}
	if d == nil || d.Status != StatusActive {
		// Excluído ou já saindo: não há cadastro a anunciar.
		return nil
	}
	// Com librenms_id conhecido, nunca pelo IP (como Service.current).
	ip := d.MgmtIP
	if d.IDs.LibreNMS != 0 {
		ip = netip.Addr{}
	}
	state, libreID, err := p.Monitor.Lookup(ctx, d.IDs.LibreNMS, ip)
	if err != nil {
		return fmt.Errorf("ler o device no librenms: %w", err)
	}
	insp, err := p.Inspector.Inspect(ctx, *d, libreID)
	if err != nil {
		return err
	}
	msg, ok := Report(*d, state, libreID, insp)
	kind := journalInfo
	if !ok {
		kind = journalWarning
	}
	if err := p.Journal.Journal(ctx, netboxID, kind, msg, p.Mode); err != nil {
		return fmt.Errorf("journal do device %s: %w", d.Name, err)
	}
	if err := p.Notifier.Send(ctx, notify.Message{Text: msg}, p.Mode); err != nil {
		// O journal já foi escrito: repetir o job o escreveria de novo.
		p.Log.WarnContext(ctx, "aviso do post_provision_check não enviado", "device", d.Name, "erro", err.Error())
	}
	return nil
}

// Report monta a mensagem do post_provision_check; ok é falso quando algo
// precisa de atenção (não descoberto, sem interfaces, divergências).
func Report(d model.Device, state LibreNMSState, libreID int, in Inspection) (string, bool) {
	ok := true
	var b strings.Builder
	fmt.Fprintf(&b, "Palantir: %s (%s) provisionado.\n", d.Name, d.MgmtIP)
	switch {
	case state == LibreNMSAbsent:
		ok = false
		b.WriteString("LibreNMS: não cadastrado.\n")
	case in.LibreNMSPorts == 0:
		ok = false
		fmt.Fprintf(&b, "LibreNMS: cadastrado (id %d), sem interfaces ainda.\n", libreID)
	default:
		fmt.Fprintf(&b, "LibreNMS: %d interfaces (id %d).\n", in.LibreNMSPorts, libreID)
	}
	switch {
	case !in.NetdiscoKnown:
		ok = false
		status := in.DiscoverStatus
		if status == "" {
			status = "sem job"
		}
		fmt.Fprintf(&b, "Netdisco: ainda não descobriu (discover: %s).\n", status)
	default:
		fmt.Fprintf(&b, "Netdisco: %d interfaces.\n", in.NetdiscoPorts)
	}
	if in.Divergences > 0 {
		ok = false
		fmt.Fprintf(&b, "Divergências entre as fontes: %d.\n", in.Divergences)
	} else {
		b.WriteString("Sem divergências entre as fontes.\n")
	}
	if len(in.Unavailable) > 0 {
		ok = false
		fmt.Fprintf(&b, "Fontes fora: %s.\n", strings.Join(in.Unavailable, ", "))
	}
	return strings.TrimRight(b.String(), "\n"), ok
}
