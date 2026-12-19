package netdiscoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

const segredo = "c0mun1dade-secreta"

type memStore struct {
	devices []Device
	state   State
	applied []Applied
}

func (m *memStore) Devices(context.Context) ([]Device, error) { return slices.Clone(m.devices), nil }
func (m *memStore) State(context.Context) (State, []Applied, error) {
	return m.state, slices.Clone(m.applied), nil
}

func (m *memStore) SaveState(_ context.Context, st State, applied []Applied) error {
	m.state = st
	if applied != nil {
		m.applied = slices.Clone(applied)
	}
	return nil
}

type memRemote struct {
	t                       *testing.T
	file                    []byte
	reads, writes, restarts int
	readErr, restartErr     error
}

func (r *memRemote) Read(context.Context) ([]byte, error) {
	r.reads++
	return slices.Clone(r.file), r.readErr
}

func (r *memRemote) Write(_ context.Context, mode model.Mode, data []byte) error {
	if mode != model.Apply {
		r.t.Fatalf("Write chamado em %s (R2)", mode)
	}
	r.writes++
	r.file = slices.Clone(data)
	return nil
}

func (r *memRemote) Restart(_ context.Context, mode model.Mode) error {
	if mode != model.Apply {
		r.t.Fatalf("Restart chamado em %s (R2)", mode)
	}
	if r.restartErr != nil {
		return r.restartErr
	}
	r.restarts++
	return nil
}

type memPending struct{ open map[string]any }

func (p *memPending) OpenPending(_ context.Context, kind, key string, detail any) error {
	if p.open == nil {
		p.open = map[string]any{}
	}
	p.open[kind+"/"+key] = detail
	return nil
}

func (p *memPending) ResolvePending(_ context.Context, kind, key string) error {
	delete(p.open, kind+"/"+key)
	return nil
}

type syncEnv struct {
	s     *Syncer
	store *memStore
	rem   *memRemote
	pend  *memPending
	logs  *bytes.Buffer
	clock time.Time
}

func dev(id int64, ip string, rev int64) Device {
	return Device{Entry: Entry{ID: id, IP: netip.MustParseAddr(ip), Community: config.NewSecret(segredo)}, Version: "v2c", Revision: rev}
}

func newSyncEnv(t *testing.T, mode model.Mode, devices ...Device) *syncEnv {
	e := &syncEnv{
		store: &memStore{devices: devices},
		rem:   &memRemote{t: t, file: []byte("database:\n  name: netdisco\n")},
		pend:  &memPending{},
		logs:  &bytes.Buffer{},
		clock: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC),
	}
	e.s = &Syncer{Store: e.store, Remote: e.rem, Pending: e.pend, Mode: mode, Target: "nd:/deployment.yml",
		RestartInterval: 10 * time.Minute, Log: slog.New(slog.NewJSONHandler(e.logs, nil)), Now: func() time.Time { return e.clock }}
	return e
}

func TestSyncGravaEReinicia(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1), dev(2, "192.0.2.2", 3))
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.True(t, res.Wrote)
	assert.True(t, res.Restarted)
	assert.Contains(t, string(e.rem.file), "tag: 'palantir-1'")
	assert.Contains(t, string(e.rem.file), "only: '192.0.2.2'")
	assert.Equal(t, 1, e.rem.restarts)
	require.Len(t, e.store.applied, 2)
	assert.Equal(t, e.clock, e.store.state.RestartedAt)
	assert.False(t, e.store.state.RestartPending)
	assert.Equal(t, "entram: palantir-1 (192.0.2.1), palantir-2 (192.0.2.2)", e.store.state.Changes)
	assert.Empty(t, e.pend.open)
}

func TestR3_SemMudancaNaoReinicia(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1))
	_, err := e.s.Run(t.Context())
	require.NoError(t, err)
	reads := e.rem.reads

	// Logo depois, sem mudança no cadastro: nem abre SSH.
	e.clock = e.clock.Add(time.Minute)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.True(t, res.Skipped)
	assert.Equal(t, reads, e.rem.reads)

	// Vencida a conferência: lê o arquivo, que está em dia; nada grava nem
	// reinicia.
	e.clock = e.clock.Add(time.Hour)
	res, err = e.s.Run(t.Context())
	require.NoError(t, err)
	assert.False(t, res.Skipped)
	assert.Equal(t, reads+1, e.rem.reads)
	assert.Equal(t, 1, e.rem.writes)
	assert.Equal(t, 1, e.rem.restarts)
	assert.Equal(t, e.clock, e.store.state.CheckedAt)
	assert.Equal(t, "entram: palantir-1 (192.0.2.1)", e.store.state.Changes, "fica a última mudança")
}

func TestR8_EntradaApagadaAMaoVolta(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1))
	_, err := e.s.Run(t.Context())
	require.NoError(t, err)
	e.rem.file = []byte("database:\n  name: netdisco\n") // alguém tirou o bloco
	e.clock = e.clock.Add(time.Hour)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.True(t, res.Wrote)
	assert.True(t, res.Restarted)
	assert.Contains(t, string(e.rem.file), "palantir-1")
	assert.Equal(t, e.clock, e.store.applied[0].WrittenAt, "a entrada regravada espera o reinício de novo")
}

func TestR8_ExclusaoTiraAEntradaDoNetdisco(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1), dev(2, "192.0.2.2", 1))
	_, err := e.s.Run(t.Context())
	require.NoError(t, err)

	// Exclusão pelo portal: o device sai do cadastro ativo.
	e.store.devices = e.store.devices[:1]
	e.clock = e.clock.Add(11 * time.Minute)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"palantir-2 (192.0.2.2)"}, res.Changes.Removed)
	assert.NotContains(t, string(e.rem.file), "palantir-2")
	assert.Equal(t, 2, e.rem.restarts)
	require.Len(t, e.store.applied, 1)
	assert.Equal(t, int64(1), e.store.applied[0].ID)
}

func TestSyncJuntaMudancasNoIntervalo(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1))
	_, err := e.s.Run(t.Context())
	require.NoError(t, err)
	reads := e.rem.reads

	e.store.devices = append(e.store.devices, dev(2, "192.0.2.2", 1))
	e.clock = e.clock.Add(2 * time.Minute)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.True(t, res.Skipped)
	assert.Equal(t, e.clock.Add(8*time.Minute), res.WaitUntil)
	assert.Equal(t, reads, e.rem.reads, "sem SSH enquanto espera")

	e.store.devices = append(e.store.devices, dev(3, "192.0.2.3", 1))
	e.clock = e.clock.Add(9 * time.Minute)
	res, err = e.s.Run(t.Context())
	require.NoError(t, err)
	assert.Len(t, res.Changes.Added, 2, "as duas mudanças num reinício")
	assert.Equal(t, 2, e.rem.restarts)
}

func TestR2_SyncEmDryRunSoMostraODiff(t *testing.T) {
	e := newSyncEnv(t, model.DryRun, dev(1, "192.0.2.1", 1))
	orig := slices.Clone(e.rem.file)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.False(t, res.Wrote)
	assert.False(t, res.Restarted)
	assert.Equal(t, orig, e.rem.file)
	assert.Zero(t, e.rem.writes)
	assert.Equal(t, "entram: palantir-1 (192.0.2.1)", e.store.state.Changes)
	assert.Empty(t, e.store.applied, "nada foi para o arquivo")
	assert.Contains(t, e.logs.String(), "mudaria")
}

func TestR10_ComunidadeNaoVaiAoLogNemAoDiff(t *testing.T) {
	for _, mode := range []model.Mode{model.DryRun, model.Apply} {
		e := newSyncEnv(t, mode, dev(1, "192.0.2.1", 1))
		_, err := e.s.Run(t.Context())
		require.NoError(t, err)
		// Arquivo quebrado: o erro e a pendência não citam a community.
		e.rem.file = append(e.rem.file, []byte("device_auth:\n  # BEGIN palantir\n  - community: '"+segredo+"'\n")...)
		e.store.devices[0].Revision = 2
		e.clock = e.clock.Add(time.Hour)
		_, err = e.s.Run(t.Context())
		require.Error(t, err)
		assert.NotContains(t, err.Error(), segredo)

		st, _ := json.Marshal(e.store.state)
		pend, _ := json.Marshal(e.pend.open)
		res, _ := json.Marshal(e.store.applied)
		for name, b := range map[string]string{"log": e.logs.String(), "estado": string(st), "pendência": string(pend), "entradas": string(res)} {
			assert.NotContains(t, b, segredo, "%s em %s", name, mode)
		}
	}
}

func TestSyncFalhaAbrePendenciaETentaDeNovo(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1))
	e.rem.readErr = errors.New("conectar a nd:22: connection refused")
	_, err := e.s.Run(t.Context())
	require.Error(t, err)
	require.Contains(t, e.pend.open, PendingFailed+"/"+pendingKey)
	assert.Contains(t, e.store.state.Error, "connection refused")

	// Sem mudança no cadastro, a próxima rodada tenta de novo (não pula).
	e.rem.readErr = nil
	e.clock = e.clock.Add(time.Minute)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.True(t, res.Restarted)
	assert.Empty(t, e.pend.open)
	assert.Empty(t, e.store.state.Error)
}

func TestSyncReinicioFalhoTentaSoOReinicio(t *testing.T) {
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1))
	e.rem.restartErr = errors.New("sudo: a password is required")
	_, err := e.s.Run(t.Context())
	require.Error(t, err)
	assert.True(t, e.store.state.RestartPending)
	assert.Equal(t, 1, e.rem.writes)
	require.Len(t, e.store.applied, 1, "a entrada está no arquivo, ainda sem valer")

	e.rem.restartErr = nil
	e.clock = e.clock.Add(time.Minute)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.False(t, res.Wrote, "o arquivo já está certo")
	assert.True(t, res.Restarted)
	assert.False(t, e.store.state.RestartPending)
}

func TestSyncDeixaSNMPv3DeFora(t *testing.T) {
	v3 := dev(2, "192.0.2.2", 1)
	v3.Version = "v3"
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1), v3)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []int64{2}, res.SNMPv3)
	assert.False(t, strings.Contains(string(e.rem.file), "palantir-2"))
}

func TestSyncCommunityInvalidaNaoSeguraOsOutros(t *testing.T) {
	ruim := dev(2, "192.0.2.2", 1)
	ruim.Community = config.NewSecret("com\ttab")
	e := newSyncEnv(t, model.Apply, dev(1, "192.0.2.1", 1), ruim)
	res, err := e.s.Run(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []int64{2}, res.Invalid)
	assert.Contains(t, string(e.rem.file), "palantir-1")
	assert.NotContains(t, string(e.rem.file), "palantir-2")
	assert.Empty(t, e.pend.open)
}
