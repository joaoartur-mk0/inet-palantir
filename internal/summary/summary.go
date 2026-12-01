// Package summary monta o resumo diário do Palantir (tarefa M4.5):
// pendências novas, decisões, provisionamentos e mudanças das últimas 24
// horas. Só lê o banco do Palantir; o envio fica com o notify.
package summary

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Querier é o que o resumo lê do banco.
type Querier interface {
	SummaryNewPendingByKind(ctx context.Context, since pgtype.Timestamptz) ([]store.SummaryNewPendingByKindRow, error)
	SummaryNewPendingSamples(ctx context.Context, arg store.SummaryNewPendingSamplesParams) ([]store.SummaryNewPendingSamplesRow, error)
	SummaryDecisions(ctx context.Context, since pgtype.Timestamptz) ([]store.SummaryDecisionsRow, error)
	SummaryOpenPending(ctx context.Context) (int32, error)
	SummaryOpenFindingsByKind(ctx context.Context) ([]store.SummaryOpenFindingsByKindRow, error)
	SummaryProvisioning(ctx context.Context, since pgtype.Timestamptz) ([]store.SummaryProvisioningRow, error)
	SummaryRuns(ctx context.Context, since pgtype.Timestamptz) ([]store.SummaryRunsRow, error)
}

// Modes são os modos em uso, para o resumo dizer o que foi só simulado.
type Modes struct{ Import, Reconcile, Provision, Approve string }

// Data é o que o resumo mostra.
type Data struct {
	Since, Until time.Time
	Modes        Modes
	PortalURL    string
	NewByKind    []store.SummaryNewPendingByKindRow
	Samples      []store.SummaryNewPendingSamplesRow
	Decisions    []store.SummaryDecisionsRow
	OpenPending  int32
	Findings     []store.SummaryOpenFindingsByKindRow
	Provisioning []store.SummaryProvisioningRow
	Runs         []store.SummaryRunsRow
}

// maxSamples limita os exemplos de pendências novas.
const maxSamples = 50

// Collect lê o banco para o período [until-24h, until].
func Collect(ctx context.Context, q Querier, until time.Time, modes Modes, portalURL string) (Data, error) {
	d := Data{Since: until.Add(-24 * time.Hour), Until: until, Modes: modes, PortalURL: portalURL}
	since := pgtype.Timestamptz{Time: d.Since, Valid: true}
	var err error
	if d.NewByKind, err = q.SummaryNewPendingByKind(ctx, since); err != nil {
		return d, fmt.Errorf("pendências novas: %w", err)
	}
	if d.Samples, err = q.SummaryNewPendingSamples(ctx, store.SummaryNewPendingSamplesParams{Since: since, MaxItems: maxSamples}); err != nil {
		return d, fmt.Errorf("exemplos de pendências: %w", err)
	}
	if d.Decisions, err = q.SummaryDecisions(ctx, since); err != nil {
		return d, fmt.Errorf("decisões: %w", err)
	}
	if d.OpenPending, err = q.SummaryOpenPending(ctx); err != nil {
		return d, fmt.Errorf("pendências abertas: %w", err)
	}
	if d.Findings, err = q.SummaryOpenFindingsByKind(ctx); err != nil {
		return d, fmt.Errorf("findings: %w", err)
	}
	if d.Provisioning, err = q.SummaryProvisioning(ctx, since); err != nil {
		return d, fmt.Errorf("provisionamento: %w", err)
	}
	if d.Runs, err = q.SummaryRuns(ctx, since); err != nil {
		return d, fmt.Errorf("execuções: %w", err)
	}
	return d, nil
}

// samplesPerKind é quantos objetos de exemplo aparecem por tipo.
const samplesPerKind = 3

// statusLabel: singular e plural de cada decisão.
var statusLabel = map[string][2]string{
	"exception": {"exceção", "exceções"}, "applied": {"aprovada", "aprovadas"}, "approved": {"aprovada", "aprovadas"},
	"open": {"reaberta", "reabertas"}, "resolved": {"resolvida", "resolvidas"},
}

var resultLabel = map[string]string{"ok": "ok", "error": "erro", "skipped": "simulada"}

// Text é a mensagem do resumo, em português, para o Telegram (texto puro).
func Text(d Data, loc *time.Location) string {
	var b strings.Builder
	f := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	f("Palantir: resumo de %s a %s\n", d.Since.In(loc).Format("02/01 15:04"), d.Until.In(loc).Format("02/01 15:04"))
	f("Modos: importação %s, reconcile %s, provisionamento %s, aprovação %s\n",
		d.Modes.Import, d.Modes.Reconcile, d.Modes.Provision, d.Modes.Approve)

	newTotal := int32(0)
	for _, k := range d.NewByKind {
		newTotal += k.Total
	}
	f("\nPendências: %d novas, %d abertas\n", newTotal, d.OpenPending)
	samples := map[string][]string{}
	for _, s := range d.Samples {
		if len(samples[s.Kind]) < samplesPerKind {
			samples[s.Kind] = append(samples[s.Kind], s.ObjectKey)
		}
	}
	for _, k := range d.NewByKind {
		f("- %s: %d", k.Kind, k.Total)
		if ex := samples[k.Kind]; len(ex) > 0 {
			more := ""
			if int(k.Total) > len(ex) {
				more = ", …"
			}
			f(" (%s%s)", strings.Join(ex, ", "), more)
		}
		f("\n")
	}
	var people []string
	auto := int32(0)
	for _, dc := range d.Decisions {
		if dc.DecidedBy == "palantir" {
			auto += dc.Total
			continue
		}
		label := dc.Status
		if l, ok := statusLabel[dc.Status]; ok {
			label = l[0]
			if dc.Total > 1 {
				label = l[1]
			}
		}
		people = append(people, fmt.Sprintf("%d %s (%s)", dc.Total, label, cmp.Or(dc.DecidedBy, "?")))
	}
	if len(people) > 0 || auto > 0 {
		f("Decisões: ")
		if len(people) > 0 {
			f("%s", strings.Join(people, ", "))
			if auto > 0 {
				f("; ")
			}
		}
		if auto > 0 {
			f("%d resolvidas sozinhas", auto)
		}
		f("\n")
	}

	if len(d.Provisioning) > 0 {
		f("\nProvisionamento:\n")
		type key struct{ target, action, mode string }
		var order []key
		parts := map[key][]string{}
		for _, p := range d.Provisioning {
			k := key{p.Target, p.Action, p.Mode}
			if _, ok := parts[k]; !ok {
				order = append(order, k)
			}
			parts[k] = append(parts[k], fmt.Sprintf("%d %s", p.Total, cmp.Or(resultLabel[p.Result], p.Result)))
		}
		for _, k := range order {
			f("- %s %s: %s (%s)\n", k.target, k.action, strings.Join(parts[k], ", "), k.mode)
		}
	}

	if len(d.Runs) > 0 {
		f("\nCiclos:\n")
		for _, r := range d.Runs {
			if r.Mode == "apply" {
				f("- %s: %d execuções (apply), %d mudanças gravadas", r.Trigger, r.Runs, r.Applied)
				if r.Failed > 0 {
					f(", %d não gravadas", r.Failed)
				}
			} else {
				f("- %s: %d execuções (%s), %d mudanças planejadas, nada gravado", r.Trigger, r.Runs, r.Mode, r.Changes)
			}
			f("\n")
		}
	}

	if len(d.Findings) > 0 {
		fs := make([]string, 0, len(d.Findings))
		for _, x := range d.Findings {
			fs = append(fs, fmt.Sprintf("%s %d", x.Kind, x.Total))
		}
		f("\nFindings abertos: %s\n", strings.Join(fs, ", "))
	}

	if newTotal == 0 && len(people) == 0 && auto == 0 && len(d.Provisioning) == 0 && len(d.Runs) == 0 {
		f("\nNada novo nas últimas 24 h.\n")
	}
	if d.PortalURL != "" {
		f("\nPortal: %s/pendencias\n", strings.TrimRight(d.PortalURL, "/"))
	}
	return b.String()
}
