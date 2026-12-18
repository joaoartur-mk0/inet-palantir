package netdiscoauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

// PendingFailed é a pendência de quando o Palantir não consegue manter o
// device_auth do Netdisco (SSH, arquivo recusado, reinício): os discovers
// esperam até ela fechar.
const PendingFailed = "netdisco_device_auth_falhou"

// pendingKey é a chave da pendência (uma só: o arquivo é um só).
const pendingKey = "netdisco-device-auth"

// Device é um device que precisa de entrada no device_auth: a community e
// a revisão dela no cadastro.
type Device struct {
	Entry
	Version  string
	Revision int64
}

// Applied é a entrada de um cadastro que está no arquivo: o IP e a revisão
// gravados e quando.
type Applied struct {
	ID        int64
	IP        netip.Addr
	Revision  int64
	WrittenAt time.Time
}

// State é o estado da sincronização (linha única no banco).
type State struct {
	Mode           model.Mode
	Fingerprint    string
	CheckedAt      time.Time
	WrittenAt      time.Time
	RestartedAt    time.Time
	RestartPending bool
	Changes        string
	Error          string
}

// Store lê o cadastro e guarda o estado.
type Store interface {
	// Devices são os devices do cadastro ativos, com Monitorar e SNMP.
	Devices(ctx context.Context) ([]Device, error)
	State(ctx context.Context) (State, []Applied, error)
	// SaveState grava o estado; applied nil mantém as entradas.
	SaveState(ctx context.Context, st State, applied []Applied) error
}

// Remote é o host do Netdisco (Host).
type Remote interface {
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, mode model.Mode, data []byte) error
	Restart(ctx context.Context, mode model.Mode) error
}

// Pending abre e fecha a pendência (o Recorder do provisionamento).
type Pending interface {
	OpenPending(ctx context.Context, kind, key string, detail any) error
	ResolvePending(ctx context.Context, kind, key string) error
}

// Syncer mantém o bloco do Palantir no device_auth (ADR 0011).
type Syncer struct {
	Store   Store
	Remote  Remote
	Pending Pending
	Mode    model.Mode
	// Target identifica o arquivo (host e caminho): trocado na
	// configuração, o job confere de novo.
	Target string
	// RestartInterval é o menor intervalo entre reinícios do backend; é
	// também o intervalo entre conferências do arquivo sem mudança no
	// cadastro (entrada apagada à mão volta, R8).
	RestartInterval time.Duration
	Log             *slog.Logger
	Now             func() time.Time
}

// Result resume uma rodada.
type Result struct {
	// Skipped: nada mudou no cadastro e a conferência não venceu.
	Skipped bool
	Changes Changes
	Wrote   bool
	// Restarted: o backend foi reiniciado (apply).
	Restarted bool
	// WaitUntil: há mudança, mas o último reinício foi há menos de
	// RestartInterval; a gravação fica para depois disso.
	WaitUntil time.Time
	// SNMPv3 são os devices fora do bloco por usar SNMP v3.
	SNMPv3 []int64
	// Invalid são os devices fora do bloco por uma community que o
	// arquivo não aceita (vazia, longa demais, caractere de controle).
	Invalid []int64
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Run faz uma rodada: lê o cadastro e, se mudou (ou a conferência venceu),
// o arquivo; grava e reinicia só quando o bloco muda (R3). Em dry-run, só
// registra o que mudaria (R2).
func (s *Syncer) Run(ctx context.Context) (Result, error) {
	if err := s.Mode.Validate(); err != nil {
		return Result{}, err
	}
	devices, err := s.Store.Devices(ctx)
	if err != nil {
		return Result{}, err
	}
	var res Result
	entries := make([]Entry, 0, len(devices))
	wanted := make([]Device, 0, len(devices))
	for _, d := range devices {
		switch strings.ToLower(strings.TrimSpace(d.Version)) {
		case "", "v1", "v2c":
		default:
			res.SNMPv3 = append(res.SNMPv3, d.ID)
			continue
		}
		if d.Community.IsZero() || checkCommunity(d.Community.Reveal()) != nil {
			// Um device com community inválida não segura os outros.
			res.Invalid = append(res.Invalid, d.ID)
			continue
		}
		entries = append(entries, d.Entry)
		wanted = append(wanted, d)
	}
	fp := s.fingerprint(wanted)
	st, applied, err := s.Store.State(ctx)
	if err != nil {
		return Result{}, err
	}
	now := s.now()
	if skip, wait := s.due(st, fp, now); skip {
		res.Skipped, res.WaitUntil = true, wait
		return res, nil
	}

	file, err := s.Remote.Read(ctx)
	if err != nil {
		return res, s.fail(ctx, st, now, err)
	}
	out, ch, err := Render(file, entries)
	if err != nil {
		return res, s.fail(ctx, st, now, err)
	}
	res.Changes = ch
	changed := !bytes.Equal(out, file)
	next := merge(applied, wanted, ch.Touched, now)
	fresh := slices.ContainsFunc(next, func(a Applied) bool { return a.WrittenAt.Equal(now) })
	needRestart := st.RestartPending || changed || fresh

	if s.Mode != model.Apply {
		st.Mode, st.Fingerprint, st.CheckedAt, st.Error = s.Mode, fp, now, ""
		st.Changes = describe(ch, changed)
		if err := s.Store.SaveState(ctx, st, nil); err != nil {
			return res, err
		}
		if changed {
			s.Log.InfoContext(ctx, "netdisco_auth em dry-run: o device_auth mudaria", "mudancas", ch.String())
		}
		return res, s.resolve(ctx)
	}

	if needRestart && !st.RestartedAt.IsZero() && now.Before(st.RestartedAt.Add(s.RestartInterval)) {
		// Junta as mudanças: cada reinício interrompe os jobs do Netdisco.
		res.WaitUntil = st.RestartedAt.Add(s.RestartInterval)
		st.Mode, st.CheckedAt, st.Error = s.Mode, now, ""
		st.Changes = "aguardando o intervalo entre reinícios: " + describe(ch, changed)
		if err := s.Store.SaveState(ctx, st, nil); err != nil {
			return res, err
		}
		return res, s.resolve(ctx)
	}
	st.Mode = s.Mode
	if changed {
		if err := s.Remote.Write(ctx, s.Mode, out); err != nil {
			return res, s.fail(ctx, st, now, err)
		}
		res.Wrote = true
		st.WrittenAt = now
		s.Log.InfoContext(ctx, "netdisco_auth: device_auth gravado", "mudancas", ch.String())
	}
	if needRestart {
		// O arquivo novo vale só depois do reinício: registra antes, para a
		// próxima rodada reiniciar se este falhar.
		st.RestartPending = true
		if err := s.Store.SaveState(ctx, st, next); err != nil {
			return res, err
		}
		if err := s.Remote.Restart(ctx, s.Mode); err != nil {
			return res, s.fail(ctx, st, now, err)
		}
		res.Restarted = true
		st.RestartedAt, st.RestartPending = s.now(), false
		s.Log.InfoContext(ctx, "netdisco_auth: backend do netdisco reiniciado")
	}
	st.Fingerprint, st.CheckedAt, st.Error = fp, now, ""
	if changed || needRestart {
		st.Changes = describe(ch, changed)
	}
	if err := s.Store.SaveState(ctx, st, next); err != nil {
		return res, err
	}
	return res, s.resolve(ctx)
}

// due diz se a rodada pode pular o SSH: o cadastro não mudou desde a
// última conferência em dia, ou mudou mas o próximo reinício ainda não
// pode acontecer.
func (s *Syncer) due(st State, fp string, now time.Time) (skip bool, waitUntil time.Time) {
	if st.Error != "" || st.RestartPending || st.Mode != s.Mode || st.CheckedAt.IsZero() {
		return false, time.Time{}
	}
	if st.Fingerprint == fp {
		return now.Before(st.CheckedAt.Add(s.RestartInterval)), time.Time{}
	}
	if s.Mode == model.Apply && !st.RestartedAt.IsZero() && now.Before(st.RestartedAt.Add(s.RestartInterval)) {
		return true, st.RestartedAt.Add(s.RestartInterval)
	}
	return false, time.Time{}
}

// fingerprint resume o conjunto desejado sem segredo: id, IP e revisão da
// SNMP de cada device, o modo e o arquivo.
func (s *Syncer) fingerprint(ds []Device) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\n%s\n", s.Mode, s.Target)
	for _, d := range ds {
		_, _ = fmt.Fprintf(h, "%d %s %d\n", d.ID, d.IP, d.Revision)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// merge monta as entradas do arquivo depois desta rodada: a de um cadastro
// que entrou ou mudou (no arquivo ou no banco) é gravada agora; as outras
// mantêm a data.
func merge(prev []Applied, ds []Device, touched []int64, now time.Time) []Applied {
	old := make(map[int64]Applied, len(prev))
	for _, a := range prev {
		old[a.ID] = a
	}
	out := make([]Applied, 0, len(ds))
	for _, d := range ds {
		a, ok := old[d.ID]
		if !ok || a.IP != d.IP || a.Revision != d.Revision || slices.Contains(touched, d.ID) {
			a = Applied{ID: d.ID, IP: d.IP, Revision: d.Revision, WrittenAt: now}
		}
		out = append(out, a)
	}
	return out
}

func describe(ch Changes, changed bool) string {
	if !changed {
		return "arquivo em dia"
	}
	if !ch.Any() {
		return "bloco reescrito (formato)"
	}
	return ch.String()
}

// fail registra o erro no estado e na pendência; a próxima rodada tenta de
// novo. A mensagem não tem community (Render e Host não a citam).
func (s *Syncer) fail(ctx context.Context, st State, now time.Time, cause error) error {
	st.Mode, st.CheckedAt, st.Error = s.Mode, now, cause.Error()
	errs := []error{cause}
	if err := s.Store.SaveState(ctx, st, nil); err != nil {
		errs = append(errs, err)
	}
	detail := map[string]any{"erro": cause.Error(), "arquivo": s.Target}
	if errors.Is(cause, ErrBlock) {
		detail["acao"] = "corrija o deployment.yml à mão; o Palantir não grava um arquivo que não entende"
	}
	if err := s.Pending.OpenPending(ctx, PendingFailed, pendingKey, detail); err != nil {
		errs = append(errs, err)
	}
	s.Log.WarnContext(ctx, "netdisco_auth falhou", "erro", cause.Error())
	return errors.Join(errs...)
}

func (s *Syncer) resolve(ctx context.Context) error {
	return s.Pending.ResolvePending(ctx, PendingFailed, pendingKey)
}
