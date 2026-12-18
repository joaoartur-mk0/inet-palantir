package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/fakes"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources"
	portalsrc "github.com/joaoartur-mk0/inet-palantir/internal/sources/portal"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

// fakeDB guarda o que a importação gravaria no banco.
type fakeDB struct {
	mu        sync.Mutex
	idMap     []store.UpsertIDMapParams
	pending   []store.UpsertPendingItemParams
	findings  []store.UpsertFindingParams
	resolved  int
	busy      bool // outro ciclo com a trava
	tries     int  // tentativas de pegar a trava
	runs      []store.InsertImportRunParams
	rows      [][]store.InsertImportRowsParams
	overrides []store.ImportOverride
	topology  [][]byte
	vlanPaths [][]byte
	vlanErr   error
	// resolvedFindings: fechamentos de findings pedidos; vlanFindingErr
	// faz falhar a gravação dos findings vlan_*.
	resolvedFindings []store.ResolveStaleFindingsParams
	vlanFindingErr   error
	absent           map[string]time.Time
	portal           []store.PortalDevice
}

func (f *fakeDB) ListActivePortalDevices(context.Context) ([]store.PortalDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.portal, nil
}

func (f *fakeDB) ListLinkedPortalDevices(context.Context) ([]store.PortalDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.PortalDevice
	for _, r := range f.portal {
		if r.NetboxID != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDB) CreateRegistryDevice(_ context.Context, a store.CreateRegistryDeviceParams) (store.PortalDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := store.PortalDevice{ID: int64(len(f.portal) + 1000), MgmtIp: a.MgmtIp, Name: a.Name, Platform: a.Platform, Site: a.Site, Role: a.Role,
		Monitored: a.Monitored, Origin: a.Origin, NetboxID: a.NetboxID, CredentialProfile: a.CredentialProfile, CreatedBy: a.UserName,
		Model: a.Model, Description: a.Description}
	if a.Owned {
		r.OwnedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	}
	f.portal = append(f.portal, r)
	return r, nil
}

func (f *fakeDB) ListDeletingPortalDevices(context.Context) ([]store.PortalDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.PortalDevice
	for _, r := range f.portal {
		if r.DeletedAt.Valid && r.NetboxID != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDB) SetPortalDeviceBaseline(_ context.Context, a store.SetPortalDeviceBaselineParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.portal {
		if r := &f.portal[i]; r.ID == a.ID && !r.OwnedAt.Valid {
			r.Name, r.Platform, r.Model, r.Site, r.Role, r.Description, r.Monitored = a.Name, a.Platform, a.Model, a.Site, a.Role, a.Description, a.Monitored
			r.OwnedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
			return 1, nil
		}
	}
	return 0, nil
}

func (f *fakeDB) ClearPortalDeviceNetBoxID(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.portal {
		if f.portal[i].ID == id {
			f.portal[i].NetboxID = nil
		}
	}
	return nil
}

func (f *fakeDB) RetirePortalDevice(_ context.Context, a store.RetirePortalDeviceParams) (store.PortalDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.portal {
		if f.portal[i].ID == a.ID {
			f.portal[i].RetiredAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
			return f.portal[i], nil
		}
	}
	return store.PortalDevice{}, pgx.ErrNoRows
}

func (f *fakeDB) SetPortalDeviceNetBoxID(_ context.Context, a store.SetPortalDeviceNetBoxIDParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.portal {
		if f.portal[i].ID == a.ID {
			f.portal[i].NetboxID = a.NetboxID
		}
	}
	return nil
}

func (f *fakeDB) MarkLinksAbsent(_ context.Context, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.absent == nil {
		f.absent = map[string]time.Time{}
	}
	for _, k := range keys {
		if _, ok := f.absent[k]; !ok {
			f.absent[k] = time.Now()
		}
	}
	return nil
}

func (f *fakeDB) ClearLinkAbsences(_ context.Context, keys []string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range keys {
		delete(f.absent, k)
	}
	return int64(len(keys)), nil
}

func (f *fakeDB) PruneLinkAbsences(_ context.Context, keep []string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.absent {
		if !slices.Contains(keep, k) {
			delete(f.absent, k)
		}
	}
	return 0, nil
}

func (f *fakeDB) LinksAbsentSince(_ context.Context, before pgtype.Timestamptz) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k, t := range f.absent {
		if !t.After(before.Time) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeDB) ReplaceTopologySnapshot(_ context.Context, a store.ReplaceTopologySnapshotParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topology = append(f.topology, a.Payload)
	return nil
}

func (f *fakeDB) ReplaceVLANPaths(_ context.Context, paths []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vlanErr != nil {
		return f.vlanErr
	}
	f.vlanPaths = append(f.vlanPaths, paths)
	return nil
}

func (f *fakeDB) ListImportOverrides(context.Context) ([]store.ImportOverride, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.overrides, nil
}

func (f *fakeDB) TryCycleLock(context.Context) (func(), bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries++
	if f.busy {
		return nil, false, nil
	}
	return func() {}, true, nil
}

func (f *fakeDB) RecordImportRun(_ context.Context, run store.InsertImportRunParams, rows []store.InsertImportRowsParams, _ int32, _ []string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, run)
	f.rows = append(f.rows, rows)
	return int64(len(f.runs)), nil
}

func (f *fakeDB) GetDeviceIDMapByNetBoxID(context.Context, *int32) (store.IDMap, error) {
	return store.IDMap{}, pgx.ErrNoRows
}

func (f *fakeDB) GetIDMap(context.Context, store.GetIDMapParams) (store.IDMap, error) {
	return store.IDMap{}, pgx.ErrNoRows
}

func (f *fakeDB) UpsertIDMap(_ context.Context, a store.UpsertIDMapParams) (store.IDMap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idMap = append(f.idMap, a)
	return store.IDMap{}, nil
}

func (f *fakeDB) UpsertPendingItem(_ context.Context, a store.UpsertPendingItemParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = append(f.pending, a)
	return nil
}

func (f *fakeDB) ResolveStalePendingItems(context.Context, store.ResolveStalePendingItemsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved++
	return 0, nil
}

func (f *fakeDB) UpsertFinding(_ context.Context, a store.UpsertFindingParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vlanFindingErr != nil && strings.HasPrefix(a.Kind, "vlan_") {
		return f.vlanFindingErr
	}
	f.findings = append(f.findings, a)
	return nil
}

func (f *fakeDB) ResolveStaleFindings(_ context.Context, a store.ResolveStaleFindingsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolvedFindings = append(f.resolvedFindings, a)
	return 0, nil
}

type importEnv struct {
	cfg, sec string
	writes   *[]string
	db       *fakeDB
	ndDown   func()
}

// ambienteImport sobe os fakes do Netdisco e do LibreNMS e um NetBox falso
// que serve testdata/netbox e aceita POST e PATCH quando allowWrite.
func ambienteImport(t *testing.T, allowWrite bool) importEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	fixtures := os.DirFS("../../testdata")
	nd := httptest.NewServer(fakes.NewNetdisco(fixtures))
	ln := httptest.NewServer(fakes.NewLibreNMS(fixtures))
	files := map[string]string{
		"/api/status/": "status.json", "/api/dcim/devices/": "devices.json", "/api/dcim/interfaces/": "interfaces.json",
		"/api/dcim/cables/": "cables.json", "/api/ipam/ip-addresses/": "ip-addresses.json", "/api/ipam/vlans/": "vlans.json", "/api/ipam/vlan-groups/": "vlan-groups.json",
		"/api/dcim/sites/": "sites.json", "/api/dcim/device-roles/": "device-roles.json", "/api/dcim/manufacturers/": "manufacturers.json",
		"/api/dcim/device-types/": "device-types.json", "/api/dcim/platforms/": "platforms.json", "/api/extras/tags/": "tags.json",
	}
	var mu sync.Mutex
	var writes []string
	next := 5000
	nb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path)
			next++
			id := next
			mu.Unlock()
			if !allowWrite {
				t.Errorf("gravação em dry-run: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			_, _ = fmt.Fprintf(w, `{"id": %d}`, id)
			return
		}
		file := files[r.URL.Path]
		b, err := os.ReadFile(filepath.Join("../../testdata/netbox", file))
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	t.Cleanup(func() { nd.Close(); ln.Close(); nb.Close() })

	dir := t.TempDir()
	env := importEnv{cfg: filepath.Join(dir, "config.yaml"), sec: filepath.Join(dir, "secrets.yaml"), writes: &writes, db: &fakeDB{}, ndDown: nd.Close}
	cfg := "env: local\ndatabase_url: \"postgres://palantir@localhost/palantir\"\n" +
		"netbox: { url: \"" + nb.URL + "\", service_username: palantir }\n" +
		"netdisco: { url: \"" + nd.URL + "\" }\nlibrenms: { url: \"" + ln.URL + "\" }\n" +
		"import:\n  output_dir: \"" + filepath.Join(dir, "import") + "\"\n" +
		"  sites:\n    - { site: pop-centro, subnets: [\"192.0.2.0/24\", \"198.51.100.0/24\"] }\n" +
		"  roles:\n    - { role: rb, platforms: [routeros-v7] }\n    - { role: sw, platforms: [huawei-vrp, datacom-dmos] }\n" +
		"    - { role: olt, platforms: [zte-zxan] }\n"
	sec := "netbox_token: \"nbt_x.y\"\nnetbox_webhook_secret: \"x\"\nnetdisco_token: \"x\"\nlibrenms_token: \"x\"\n"
	require.NoError(t, os.WriteFile(env.cfg, []byte(cfg), 0o600))
	require.NoError(t, os.WriteFile(env.sec, []byte(sec), 0o600))

	prev := openImportStore
	openImportStore = func(context.Context, string) (importStore, func(), error) { return env.db, func() {}, nil }
	t.Cleanup(func() { openImportStore = prev })
	return env
}

func TestR2_ImportDryRunNaoChamaNetBox(t *testing.T) {
	env := ambienteImport(t, false)
	out := filepath.Join(t.TempDir(), "planilhas")
	code, stdout, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", out)
	require.Equal(t, 0, code, stderr)
	assert.Empty(t, *env.writes)
	assert.Empty(t, env.db.idMap, "dry-run não grava vínculos nem pendências")
	assert.Empty(t, env.db.pending)
	require.Len(t, env.db.runs, 1, "a execução fica no banco do Palantir (ADR 0007)")
	assert.Equal(t, "dry-run", env.db.runs[0].Mode)
	assert.Equal(t, "all", env.db.runs[0].Scope)
	assert.Contains(t, stdout, "Execução registrada: #1")
	assert.Contains(t, stdout, "Importação (dry-run)")
	assert.Contains(t, stdout, "Dry-run: nada foi gravado")
	assert.Contains(t, stdout, "device")
	for _, f := range []string{"devices", "interfaces", "vlans", "ips", "enlaces", "nao_resolvidos"} {
		_, err := os.Stat(filepath.Join(out, f+".csv"))
		require.NoError(t, err, f)
	}

	// Duas simulações, mesmas planilhas (R3).
	out2 := filepath.Join(t.TempDir(), "planilhas")
	code, _, _ = runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", out2)
	require.Equal(t, 0, code)
	a, err := os.ReadFile(filepath.Join(out, "interfaces.csv"))
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(out2, "interfaces.csv"))
	require.NoError(t, err)
	assert.Equal(t, a, b)
}

func TestImportApplyGravaERegistraNoBanco(t *testing.T) {
	env := ambienteImport(t, true)
	code, stdout, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--apply")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Importação (apply)")
	assert.Contains(t, stdout, "Não gravadas: 0")
	require.NotEmpty(t, *env.writes)
	for _, w := range *env.writes {
		assert.True(t, strings.HasPrefix(w, "POST ") || strings.HasPrefix(w, "PATCH "), w)
	}
	assert.NotEmpty(t, env.db.idMap, "vínculos entre as ferramentas (M2.4)")
	for _, m := range env.db.idMap {
		require.NotNil(t, m.NetboxID, m.CanonicalKey)
	}
	assert.Equal(t, 1, env.db.resolved, "leitura completa fecha pendências antigas")
	assert.Contains(t, stdout, "Planilhas: ")
	require.Len(t, env.db.runs, 1)
	assert.Equal(t, "apply", env.db.runs[0].Mode)
}

// csvLines conta as linhas de dados (sem cabeçalho) dos CSVs de dir.
func csvLines(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	for _, s := range importer.Sheets {
		f, err := os.Open(filepath.Join(dir, s+".csv"))
		require.NoError(t, err)
		recs, err := csv.NewReader(f).ReadAll()
		require.NoError(t, f.Close())
		require.NoError(t, err)
		n += len(recs) - 1
	}
	return n
}

func TestR9_TodaResolucaoVaiParaOBanco(t *testing.T) {
	env := ambienteImport(t, false)
	out := t.TempDir()
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", out)
	require.Equal(t, 0, code, stderr)
	require.Len(t, env.db.rows, 1)
	rows := env.db.rows[0]
	require.NotEmpty(t, rows)
	assert.Len(t, rows, csvLines(t, out), "cada linha das planilhas também vai para o banco")
	for i, r := range rows {
		assert.Equal(t, int32(i), r.Seq, "na ordem dos CSVs") //nolint:gosec // i pequeno
		assert.NotEmpty(t, r.Sheet)
	}
}

func TestImportDryRunSemBancoGeraAsPlanilhasESaiComErro(t *testing.T) {
	env := ambienteImport(t, false)
	openImportStore = func(context.Context, string) (importStore, func(), error) {
		return nil, nil, errors.New("connection refused")
	}
	out := t.TempDir()
	code, stdout, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", out)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "execução não registrada")
	assert.NotContains(t, stdout, "Execução registrada")
	assert.Positive(t, csvLines(t, out), "as planilhas saem assim mesmo")
	assert.Empty(t, *env.writes)
}

func TestImportApplySemBancoNaoComeca(t *testing.T) {
	env := ambienteImport(t, true)
	openImportStore = func(context.Context, string) (importStore, func(), error) {
		return nil, nil, errors.New("connection refused")
	}
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--apply", "--out", t.TempDir())
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "abrir o banco")
	assert.Empty(t, *env.writes, "nada vai ao NetBox sem o banco")
}

func TestImportComUmaFonteForaContinuaESaiComErro(t *testing.T) {
	env := ambienteImport(t, true)
	env.ndDown()
	code, stdout, _ := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--apply", "--out", t.TempDir())
	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "Fonte indisponível: netdisco")
	assert.Zero(t, env.db.resolved, "leitura incompleta não fecha pendências")
	assert.Empty(t, env.db.topology, "com uma fonte fora, a foto boa da topologia fica")
	assert.Empty(t, env.db.vlanPaths, "nem os caminhos de VLAN")
}

func TestImportModoDaConfiguracaoEDryRunForcado(t *testing.T) {
	env := ambienteImport(t, false)
	raw, err := os.ReadFile(env.cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(env.cfg, append(raw, []byte("modes:\n  import: apply\n")...), 0o600))
	// modes.import: apply, mas --dry-run força a simulação.
	code, stdout, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--dry-run", "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Importação (dry-run)")
	assert.Empty(t, *env.writes)

	code, _, stderr = runArgs(t, "import", "--apply", "--dry-run")
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "juntos")
}

func TestImportModoApplyNaConfiguracaoGrava(t *testing.T) {
	env := ambienteImport(t, true)
	raw, err := os.ReadFile(env.cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(env.cfg, append(raw, []byte("modes:\n  import: apply\n")...), 0o600))
	code, stdout, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Importação (apply)")
	assert.NotEmpty(t, *env.writes)
}

func TestImportComDeviceLeONetBoxInteiro(t *testing.T) {
	env := ambienteImport(t, false)
	out := t.TempDir()
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--device", "dev-06", "--out", out)
	require.Equal(t, 0, code, stderr)
	dev, err := os.ReadFile(filepath.Join(out, "devices.csv"))
	require.NoError(t, err)
	assert.NotContains(t, string(dev), "não observado", "fora do escopo não é não observado")
}

func TestImportRecusaOpcaoInvalida(t *testing.T) {
	code, _, stderr := runArgs(t, "import", "--timeout", "0s")
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "--timeout")
	code, _, _ = runArgs(t, "import", "solto")
	assert.Equal(t, 2, code)
}

func TestR11_FalhaDeLeituraNaoFechaPendencias(t *testing.T) {
	db := &fakeDB{}
	view := &model.View{Failures: []model.Failure{{Device: "DEV-01", Error: "timeout"}}}
	res := &importer.Result{Unresolved: []importer.Unresolved{{Kind: importer.UnresolvedNoSite, Key: "DEV-02"}}}
	err := persist(context.Background(), db, slog.New(slog.DiscardHandler), view, &model.Intended{}, res, model.ApplyResult{}, true)
	require.NoError(t, err)
	assert.Zero(t, db.resolved, "device sem leitura: pendências antigas ficam abertas")
	require.Len(t, db.findings, 1)
	assert.Equal(t, "collect_failed", db.findings[0].Kind)
	require.Len(t, db.pending, 1)

	err = persist(context.Background(), db, slog.New(slog.DiscardHandler), &model.View{}, &model.Intended{}, res, model.ApplyResult{}, true)
	require.NoError(t, err)
	assert.Equal(t, 1, db.resolved)
}

func TestPrintFailuresMostraACausaEResumeACascata(t *testing.T) {
	fail := func(kind, key, field, err string) model.FailedChange {
		return model.FailedChange{Change: model.Change{Kind: kind, Key: key, Field: field}, Error: err}
	}
	var b strings.Builder
	printFailures(&b, []model.FailedChange{
		fail("device", "SW-1", "name", "netbox: POST /api/dcim/devices/: HTTP 400: name: Já existe."),
		fail("device", "SW-1", "site", "netbox: POST /api/dcim/devices/: HTTP 400: name: Já existe."),
		fail("interface", "SW-1|ge1", "device", `device: referência não resolvida: device "SW-1"`),
		fail("interface", "SW-1|ge1", "name", `device: referência não resolvida: device "SW-1"`),
		fail("interface", "SW-1|ge2", "device", `device: referência não resolvida: device "SW-1"`),
		fail("ip", "10.0.0.1/24", "interface", `interface: referência não resolvida: interface "SW-1|ge1"`),
	})
	out := b.String()
	assert.Equal(t, 1, strings.Count(out, "Já existe"), "uma linha por objeto")
	assert.Contains(t, out, "  - device SW-1 (): netbox: POST /api/dcim/devices/: HTTP 400: name: Já existe.")
	assert.Contains(t, out, "Dependentes não gravados: 3 objetos")
	assert.Contains(t, out, `device "SW-1": 2`)
	assert.Contains(t, out, `interface "SW-1|ge1": 1`)
	assert.NotContains(t, out, "interface SW-1|ge1 name")

	// Motivos diferentes no mesmo objeto aparecem juntos; quem falhou por
	// conta própria não conta como dependente; não tentados viram total.
	b.Reset()
	printFailures(&b, []model.FailedChange{
		fail("device", "RB", "name", "HTTP 400: name: Já existe."),
		fail("device", "RB", "platform", "HTTP 400: platform: Só ZTE."),
		fail("device", "RB", "tags", `tags: referência não resolvida: tag "x"`),
		fail("interface", "RB|e1", "name", "não tentada: context deadline exceeded"),
		fail("interface", "RB|e2", "name", "não tentada: context deadline exceeded"),
	})
	out = b.String()
	assert.Contains(t, out, "  - device RB (): HTTP 400: name: Já existe.; HTTP 400: platform: Só ZTE.")
	assert.NotContains(t, out, "Dependentes")
	assert.Contains(t, out, "Não tentados: 2 objetos")
	assert.NotContains(t, out, "RB|e1")
}

func TestLoadOverridesDoBanco(t *testing.T) {
	site := "pop-norte"
	db := &fakeDB{overrides: []store.ImportOverride{{Device: "DEV-99", Site: &site, DecidedBy: "chefe"}}}
	ov, err := loadOverrides(t.Context(), db)
	require.NoError(t, err)
	assert.Equal(t, map[string]importer.Override{"DEV-99": {Site: "pop-norte", By: "chefe"}}, ov)
	none, err := loadOverrides(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestCicloCompletoGravaAFotoDaTopologia(t *testing.T) {
	env := ambienteImport(t, false)
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	require.Len(t, env.db.topology, 1, "também em dry-run")
	var snap topology.Snapshot
	require.NoError(t, json.Unmarshal(env.db.topology[0], &snap))
	assert.NotEmpty(t, snap.Devices)

	// O ciclo de um device não substitui a foto da rede inteira.
	code, _, stderr = runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--device", "dev-06", "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Len(t, env.db.topology, 1)
}

func TestAusenciaDeConexaoRetiraDepoisDaCarencia(t *testing.T) {
	db := &fakeDB{}
	nb := &model.Intended{Links: []model.Link{
		{A: model.IfRef{Device: "A", Interface: "e1"}, B: model.IfRef{Device: "B", Interface: "e1"}, NetBoxID: 10, Status: model.LinkConnected},
		{A: model.IfRef{Device: "B", Interface: "e4"}, B: model.IfRef{Device: "C", Interface: "e4"}, NetBoxID: 13, Status: model.LinkConnected},
	}}
	novo := func() *importer.Result {
		return &importer.Result{Presence: map[string]bool{"cable:10": true, "cable:13": false}}
	}
	log := slog.New(slog.DiscardHandler)

	// Primeiro ciclo: começa a contar, nada é retirado.
	res := novo()
	require.NoError(t, trackLinkAbsence(t.Context(), db, res, nb, 24*time.Hour, log))
	assert.Empty(t, res.Plan.Changes)
	assert.Contains(t, db.absent, "cable:13")

	// Passou da carência: retirada (decommissioning), sem apagar (R4).
	db.absent["cable:13"] = time.Now().Add(-25 * time.Hour)
	res = novo()
	require.NoError(t, trackLinkAbsence(t.Context(), db, res, nb, 24*time.Hour, log))
	require.Len(t, res.Plan.Changes, 1)
	assert.Equal(t, model.LinkDecommissioning, res.Plan.Changes[0].To)
	assert.Equal(t, 13, res.Plan.Changes[0].ObjectID)

	// Vista de novo: a contagem zera.
	res = &importer.Result{Presence: map[string]bool{"cable:10": true, "cable:13": true}}
	require.NoError(t, trackLinkAbsence(t.Context(), db, res, nb, 24*time.Hour, log))
	assert.NotContains(t, db.absent, "cable:13")
	assert.Empty(t, res.Plan.Changes)

	// Device que falhou (fora de Presence): a contagem não zera.
	db.absent["cable:13"] = time.Now().Add(-2 * time.Hour)
	res = &importer.Result{Presence: map[string]bool{"cable:10": true}}
	require.NoError(t, trackLinkAbsence(t.Context(), db, res, nb, 24*time.Hour, log))
	assert.Contains(t, db.absent, "cable:13")
}

func TestR11_FonteForaNaoContaAusenciaDeConexao(t *testing.T) {
	env := ambienteImport(t, true)
	env.ndDown()
	code, _, _ := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--apply", "--out", t.TempDir())
	assert.Equal(t, 1, code)
	assert.Empty(t, env.db.absent, "com uma fonte fora nenhuma conexão conta ausência")
}

func TestDeviceDoPortalEntraNoCicloComPerfilETag(t *testing.T) {
	env := ambienteImport(t, false)
	env.db.portal = []store.PortalDevice{
		// Nenhuma fonte enxerga: entra como device da fonte portal.
		{MgmtIp: netip.MustParseAddr("192.0.2.77"), Platform: new("huawei-vrp"), CredentialProfile: new("padrao-huawei"), CreatedBy: "chefe", Monitored: true},
		// Sem monitorar: criado sem a tag (M4.11).
		{MgmtIp: netip.MustParseAddr("192.0.2.78"), Platform: new("huawei-vrp"), CredentialProfile: new("padrao-huawei"), CreatedBy: "chefe"},
	}
	out := t.TempDir()
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", out)
	require.Equal(t, 0, code, stderr)
	raw, err := os.ReadFile(filepath.Join(out, "devices.csv"))
	require.NoError(t, err)
	txt := string(raw)
	assert.Contains(t, txt, "DEV-192-0-2-77")
	assert.Contains(t, txt, "padrao-huawei")
	assert.Contains(t, txt, model.TagImported+","+model.TagMonitor)
	assert.Contains(t, txt, "cadastro de chefe no portal")
	assert.Contains(t, txt, "DEV-192-0-2-78,tags,,,,"+model.TagImported+",objeto criado pela importação; sem monitorar")
	ips, err := os.ReadFile(filepath.Join(out, "ips.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(ips), "192.0.2.77/32", "o IP vai para a interface mgmt e vira primário")
}

func TestDevicesDoPortalForaDoEscopoFicamDeFora(t *testing.T) {
	db := &fakeDB{portal: []store.PortalDevice{
		{MgmtIp: netip.MustParseAddr("10.0.0.1"), CredentialProfile: new("p"), CreatedBy: "chefe"},
		{MgmtIp: netip.MustParseAddr("10.0.0.2"), Name: new("SW-X"), CredentialProfile: new("p"), CreatedBy: "chefe"},
	}}
	log := slog.New(slog.DiscardHandler)
	decl, obs, _ := portalDevices(t.Context(), db, nil, nil, sources.Scope{Devices: []string{"10.0.0.2"}}, log)
	require.NotNil(t, obs)
	require.Len(t, obs.Devices, 1)
	assert.Equal(t, "SW-X", obs.Devices[0].Name)
	assert.Len(t, decl, 1)

	decl, obs, _ = portalDevices(t.Context(), nil, nil, nil, sources.Scope{}, log)
	assert.Nil(t, decl)
	assert.Nil(t, obs, "sem banco, sem cadastros")

	// O cadastro em dry-run entra só na memória; o já criado fica de fora.
	db.portal[1].NetboxID = new(int32(7))
	extra := []portalsrc.Device{{IP: netip.MustParseAddr("10.0.0.3"), Profile: "p", By: "chefe"}}
	decl, obs, _ = portalDevices(t.Context(), db, extra, nil, sources.Scope{}, log)
	require.NotNil(t, obs)
	var ips []netip.Addr
	for _, d := range obs.Devices {
		ips = append(ips, d.MgmtIP)
	}
	assert.ElementsMatch(t, []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("10.0.0.3")}, ips)
	assert.Len(t, decl, 2)
}

func TestCadastroPendenteVinculadoPorQualquerCiclo(t *testing.T) {
	ip := func(s string) netip.Addr { return netip.MustParseAddr(s) }
	db := &fakeDB{portal: []store.PortalDevice{
		{ID: 1, MgmtIp: ip("192.0.2.1"), CredentialProfile: new("p1"), CreatedBy: "chefe"}, // criado neste ciclo
		{ID: 2, MgmtIp: ip("192.0.2.2"), CredentialProfile: new("p1"), CreatedBy: "chefe"}, // já existia com o IP
		{ID: 3, MgmtIp: ip("192.0.2.3"), CredentialProfile: new("p1"), CreatedBy: "chefe"}, // ainda sem device
	}}
	r := &cycleResult{
		view: &model.View{Devices: []model.Device{{Name: "DEV-192-0-2-1", MgmtIP: ip("192.0.2.1")}, {Name: "SW-B", MgmtIP: ip("192.0.2.2")},
			{Name: "DEV-192-0-2-3", MgmtIP: ip("192.0.2.3")}}},
		nb:      &model.Intended{Devices: []model.Device{{Name: "SW-B", MgmtIP: ip("192.0.2.2"), IDs: model.ExternalIDs{NetBox: 20}}}},
		res:     &importer.Result{Devices: map[string]string{"DEV-192-0-2-1": "DEV-192-0-2-1", "SW-B": "SW-B", "DEV-192-0-2-3": "DEV-192-0-2-3"}},
		applied: model.ApplyResult{Created: map[string]int{model.RefKey(model.KindDevice, "DEV-192-0-2-1"): 10}},
	}
	var journals []string
	journal := func(_ context.Context, id int, _, msg string, m model.Mode) error {
		assert.Equal(t, model.Apply, m)
		journals = append(journals, fmt.Sprintf("%d %s", id, msg))
		return nil
	}
	linkPortalDevices(t.Context(), db, slices.Clone(db.portal), r, journal, slog.New(slog.DiscardHandler))
	require.NotNil(t, db.portal[0].NetboxID)
	assert.EqualValues(t, 10, *db.portal[0].NetboxID)
	require.NotNil(t, db.portal[1].NetboxID)
	assert.EqualValues(t, 20, *db.portal[1].NetboxID)
	assert.Nil(t, db.portal[2].NetboxID, "sem device, o cadastro segue pendente")
	assert.Equal(t, []string{"10 Cadastrado por chefe no Palantir (cadastro #1 do portal), perfil p1."}, journals,
		"só o device criado neste ciclo ganha o journal")
}

func TestDeclaradoVistoSemInterfaceGanhaMgmt(t *testing.T) {
	env := ambienteImport(t, false)
	env.db.portal = []store.PortalDevice{
		// As fontes enxergam o device pelo IP do SNMP, mas não o informam em
		// nenhuma interface: o cadastro não entra como fonte, e o importer
		// põe o IP na interface mgmt, como primário.
		{MgmtIp: netip.MustParseAddr("198.51.100.7"), CredentialProfile: new("padrao-huawei"), CreatedBy: "chefe"},
	}
	out := t.TempDir()
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", out)
	require.Equal(t, 0, code, stderr)
	ips, err := os.ReadFile(filepath.Join(out, "ips.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(ips), "198.51.100.7/32")
	assert.Contains(t, string(ips), "DEV-12|mgmt")
	devs, err := os.ReadFile(filepath.Join(out, "devices.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(devs), "primary_ip")
	assert.NotContains(t, stderr, importer.UnresolvedMgmtIP)
	entries, err := os.ReadDir(out)
	require.NoError(t, err)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(out, e.Name()))
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "198.51.100.7 não aparece", e.Name())
	}
}

func TestCicloCompletoGravaOsCaminhosDeVLAN(t *testing.T) {
	env := ambienteImport(t, false)
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	require.Len(t, env.db.vlanPaths, 1, "também em dry-run")
	var paths []vlanpath.Path
	require.NoError(t, json.Unmarshal(env.db.vlanPaths[0], &paths))
	assert.NotEmpty(t, paths)

	// O ciclo de um device não substitui os caminhos da rede inteira.
	code, _, stderr = runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--device", "dev-06", "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Len(t, env.db.vlanPaths, 1)
}

func TestR11_FalhaNosCaminhosDeVLANNaoDerrubaOCiclo(t *testing.T) {
	env := ambienteImport(t, false)
	env.db.vlanErr = errors.New("banco fora")
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Len(t, env.db.topology, 1, "o resto do ciclo segue")
	assert.Empty(t, env.db.vlanPaths)
	assert.Len(t, env.db.runs, 1, "a execução é registrada")
}

// vlanFindings são os findings vlan_* gravados e os fechamentos pedidos
// para eles.
func vlanFindings(db *fakeDB) ([]store.UpsertFindingParams, []store.ResolveStaleFindingsParams) {
	db.mu.Lock()
	defer db.mu.Unlock()
	var fs []store.UpsertFindingParams
	for _, f := range db.findings {
		if strings.HasPrefix(f.Kind, "vlan_") {
			fs = append(fs, f)
		}
	}
	var rs []store.ResolveStaleFindingsParams
	for _, r := range db.resolvedFindings {
		if r.Origin == vlanpath.FindingOrigin {
			rs = append(rs, r)
		}
	}
	return fs, rs
}

func TestCicloCompletoGravaFindingsDeVLAN(t *testing.T) {
	env := ambienteImport(t, false)
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	fs, rs := vlanFindings(env.db)
	require.NotEmpty(t, fs, "também em dry-run")
	for _, f := range fs {
		var d vlanpath.FindingDetail
		require.NoError(t, json.Unmarshal(f.Detail, &d))
		assert.Equal(t, vlanpath.FindingOrigin, d.Origem, f.ObjectKey)
		assert.NotEmpty(t, d.Texto, f.ObjectKey)
	}
	kinds := make([]string, 0, len(rs))
	for _, r := range rs {
		kinds = append(kinds, r.Kind)
		assert.NotNil(t, r.Seen, r.Kind)
	}
	assert.ElementsMatch(t, vlanpath.Kinds, kinds, "fecha os que sumiram, por tipo")

	// O ciclo de um device não abre nem fecha findings de VLAN.
	code, _, stderr = runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--device", "dev-06", "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	fs2, rs2 := vlanFindings(env.db)
	assert.Len(t, fs2, len(fs))
	assert.Len(t, rs2, len(rs))
}

func TestR3_FindingsDeVLANNaoDuplicam(t *testing.T) {
	env := ambienteImport(t, false)
	for range 2 {
		code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
		require.Equal(t, 0, code, stderr)
	}
	fs, rs := vlanFindings(env.db)
	require.NotEmpty(t, fs)
	require.Zero(t, len(fs)%2)
	first, second := fs[:len(fs)/2], fs[len(fs)/2:]
	// Mesmas chaves nos dois ciclos (o UpsertFinding atualiza o aberto) e
	// nada visto no primeiro é fechado pelo segundo.
	assert.Equal(t, first, second)
	half := len(rs) / 2
	for i := range half {
		assert.Equal(t, rs[i].Seen, rs[half+i].Seen, rs[i].Kind)
	}
}

func TestR11_FalhaNosFindingsDeVLANNaoDerrubaOCiclo(t *testing.T) {
	env := ambienteImport(t, false)
	env.db.vlanFindingErr = errors.New("banco fora")
	code, _, stderr := runArgs(t, "import", "--config", env.cfg, "--secrets", env.sec, "--out", t.TempDir())
	require.Equal(t, 0, code, stderr)
	assert.Len(t, env.db.vlanPaths, 1, "os caminhos são gravados")
	assert.Len(t, env.db.runs, 1, "a execução é registrada")
	_, rs := vlanFindings(env.db)
	assert.Empty(t, rs, "sem gravar todos, nada é fechado")
}

func TestR11_FalhaDeLeituraNaoFechaFindingsDeVLAN(t *testing.T) {
	db := &fakeDB{}
	fs := []vlanpath.Finding{{Kind: vlanpath.KindNoOrigin, Severity: vlanpath.SeverityInfo, ObjectKey: "vlan:10"}}
	require.NoError(t, saveVLANFindings(context.Background(), db, fs, false))
	require.Len(t, db.findings, 1, "o que foi visto é gravado")
	assert.Empty(t, db.resolvedFindings, "device sem leitura: os abertos ficam")

	require.NoError(t, saveVLANFindings(context.Background(), db, nil, true))
	require.Len(t, db.resolvedFindings, len(vlanpath.Kinds))
	for _, r := range db.resolvedFindings {
		assert.Equal(t, []string{}, r.Seen, "nenhum visto: fecha todos os abertos de origem vlanpath")
	}
}
