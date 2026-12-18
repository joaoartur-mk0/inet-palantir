package portal

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
	"github.com/joaoartur-mk0/inet-palantir/internal/topology"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

// Store é o que o portal lê do banco do Palantir (M4.2). Tudo vem do banco:
// o reconcile o mantém em dia a cada poucos minutos, e as páginas não leem
// o NetBox a cada acesso.
type Store interface {
	LatestJobs(ctx context.Context) ([]store.LatestJobsRow, error)
	ListImportRuns(ctx context.Context, maxRuns int32) ([]store.ImportRun, error)
	GetImportRun(ctx context.Context, id int64) (store.ImportRun, error)
	SearchImportRows(ctx context.Context, arg store.SearchImportRowsParams) ([]store.ImportRow, error)
	DeviceImportRows(ctx context.Context, arg store.DeviceImportRowsParams) ([]store.ImportRow, error)
	ListPendingItems(ctx context.Context, arg store.ListPendingItemsParams) ([]store.PendingItem, error)
	ListOpenFindings(ctx context.Context, maxItems int32) ([]store.Finding, error)
	DeviceIDMapsByName(ctx context.Context, name string) ([]store.IDMap, error)
	ProvisioningLogByDevice(ctx context.Context, arg store.ProvisioningLogByDeviceParams) ([]store.ProvisioningLog, error)
	PendingItemsByObject(ctx context.Context, keys []string) ([]store.PendingItem, error)
	LatestTopologySnapshot(ctx context.Context) (store.LatestTopologySnapshotRow, error)
	LatestTopologySnapshotID(ctx context.Context) (int64, error)
	ListVLANPaths(ctx context.Context) ([]store.ListVLANPathsRow, error)
	GetVLANPath(ctx context.Context, vlanID int32) (store.GetVLANPathRow, error)
	FindingsByVLAN(ctx context.Context, vlan string) ([]store.Finding, error)
	ListDeviceInventory(ctx context.Context, arg store.ListDeviceInventoryParams) ([]store.DeviceInventory, error)
	CountDeviceInventory(ctx context.Context) ([]store.CountDeviceInventoryRow, error)
	GetDeviceInventory(ctx context.Context, netboxID int32) (store.DeviceInventory, error)
	ListSyncMatrix(ctx context.Context, maxRows int32) ([]store.ListSyncMatrixRow, error)
	ListInventoryOutsideRegistry(ctx context.Context, maxRows int32) ([]store.ListInventoryOutsideRegistryRow, error)
	GetNetdiscoAuthState(ctx context.Context) ([]store.NetdiscoAuthState, error)
}

// Handler serve as páginas e a API JSON do portal.
type Handler struct {
	Store   Store
	Version string
	Log     *slog.Logger
	// Manage é a área de gerência (approver); nil desliga.
	Manage *Manage
	// Decider decide sobre pendências (M4.3); nil deixa os botões sem
	// efeito. Só vale com Manage (token CSRF).
	Decider Decider
	// Devices cadastra devices pelo portal (M4.8); nil desliga. Só vale
	// com Manage (token CSRF).
	Devices DeviceManager
	// Enqueue pede o provisionamento pela página Provisionamento (M4.11);
	// nil esconde o botão "Tentar agora". Só vale com Manage (token CSRF).
	Enqueue EnqueueProvision
	// DeviceAuth diz se o Palantir mantém o device_auth do Netdisco
	// (netdisco.device_auth, ADR 0011); nil vale desligado.
	DeviceAuth func() bool
	pages      map[string]*template.Template

	// Última foto da topologia já lida: o mapa e o detalhe de cada device
	// a reusam até o id mudar, em vez de ler e decodificar o JSON a cada
	// requisição.
	snapMu sync.Mutex
	snapID int64
	snap   topology.Snapshot
}

// Limites das listas (o portal é para poucos usuários; nada de paginação
// elaborada).
const (
	maxRuns    = 100
	maxItems   = 500
	maxRows    = 500
	queryLimit = 10 * time.Second
)

// New prepara os templates embutidos.
func New(s Store, version string, log *slog.Logger) (*Handler, error) {
	h := &Handler{Store: s, Version: version, Log: log, pages: map[string]*template.Template{}}
	funcs := h.funcs()
	for _, p := range []string{"inicio", "execucoes", "execucao", "linhas", "pendencias", "mudancas", "equipamento", "mapa", "cadastro", "vlans", "vlan", "provisionamento", "sincronizacao"} {
		files := []string{"templates/layout.html", "templates/" + p + ".html"}
		switch p {
		case "linhas":
			files = files[1:]
		case "execucao":
			files = append(files, "templates/linhas.html")
		}
		t, err := template.New("").Funcs(funcs).ParseFS(templateFS, files...)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", p, err)
		}
		h.pages[p] = t
	}
	return h, nil
}

func (h *Handler) funcs() template.FuncMap {
	return template.FuncMap{"when": formatTime, "json": prettyJSON, "summary": summaryText, "approvable": approvable, "retryable": retryable, "vlanstatus": vlanStatusLabel, "stateclass": inventoryStateClass, "retryablestate": retryableState}
}

// Register registra as páginas e a API JSON no grupo já autenticado.
func (h *Handler) Register(g *gin.RouterGroup) {
	static, _ := fs.Sub(staticFS, "static")
	g.StaticFS("/static", http.FS(static))
	g.GET("/", h.inicio)
	g.GET("/execucoes", h.execucoes)
	g.GET("/execucoes/:id", h.execucao)
	g.GET("/execucoes/:id/linhas", h.linhas)
	g.GET("/pendencias", h.pendencias)
	g.GET("/mudancas", h.mudancas)
	g.GET("/equipamento", h.equipamento)
	g.GET("/api/v1/status", h.apiStatus)
	g.GET("/api/v1/pending", h.apiPending)
	g.GET("/mapa", h.mapa)
	g.GET("/api/v1/map", h.apiMap)
	g.GET("/api/v1/map/device", h.apiMapDevice)
	g.GET("/vlans", h.vlans)
	g.GET("/vlans/:id", h.vlan)
	g.GET("/api/v1/vlans", h.apiVLANs)
	g.GET("/api/v1/vlans/:group/:id/path", h.apiVLANPath)
	g.GET("/export/:file", h.exportTopology)
	g.GET("/export/vlan/:file", h.exportVLAN)
	h.registerProvisioning(g)
	h.registerSync(g)
	if h.Manage != nil {
		h.Manage.register(g, h)
		if h.Devices != nil {
			h.registerCadastro(g)
		}
	}
}

// view são os dados comuns de toda página.
type view struct {
	User     string
	Approver bool
	Version  string
	CSRF     string
	Page     string
	// Cadastro liga o link da página de devices do portal (M4.8).
	Cadastro bool
	Data     any
}

func (h *Handler) render(c *gin.Context, page string, data any) {
	user, role := api.CurrentUser(c)
	v := view{User: user, Approver: role == api.RoleApprover, Version: h.Version, Page: page, Data: data,
		Cadastro: h.Devices != nil && h.Manage != nil}
	if h.Manage != nil {
		v.CSRF = h.Manage.csrfToken(user)
	}
	name := "layout"
	if page == "linhas" {
		name = "linhas"
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	if err := h.pages[page].ExecuteTemplate(c.Writer, name, v); err != nil {
		h.Log.ErrorContext(c.Request.Context(), "página do portal", "pagina", page, "erro", err.Error())
	}
}

func (h *Handler) fail(c *gin.Context, what string, err error) {
	h.Log.ErrorContext(c.Request.Context(), "portal: "+what, "erro", err.Error())
	c.String(http.StatusInternalServerError, "erro ao ler %s; veja o log do serviço", what)
}

func queryCtx(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Request.Context(), queryLimit)
}

func (h *Handler) inicio(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	jobs, err := h.Store.LatestJobs(ctx)
	if err != nil {
		h.fail(c, "os jobs", err)
		return
	}
	runs, err := h.Store.ListImportRuns(ctx, 10)
	if err != nil {
		h.fail(c, "as execuções", err)
		return
	}
	open, err := h.Store.ListPendingItems(ctx, store.ListPendingItemsParams{Status: "open", MaxItems: maxItems})
	if err != nil {
		h.fail(c, "as pendências", err)
		return
	}
	h.render(c, "inicio", map[string]any{"Jobs": jobs, "Runs": runs, "Open": len(open), "Sync": h.Manage != nil && h.Manage.Sync != nil})
}

func (h *Handler) execucoes(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	runs, err := h.Store.ListImportRuns(ctx, maxRuns)
	if err != nil {
		h.fail(c, "as execuções", err)
		return
	}
	h.render(c, "execucoes", runs)
}

// runRows resolve a execução que guarda as linhas (rows_from, migração 00007).
func runRows(r store.ImportRun) int64 {
	if r.RowsFrom != nil {
		return *r.RowsFrom
	}
	return r.ID
}

func (h *Handler) loadRun(c *gin.Context) (store.ImportRun, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.String(http.StatusBadRequest, "execução inválida")
		return store.ImportRun{}, false
	}
	ctx, cancel := queryCtx(c)
	defer cancel()
	r, err := h.Store.GetImportRun(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		c.String(http.StatusNotFound, "execução #%d não existe (a retenção pode tê-la apagado)", id)
		return r, false
	}
	if err != nil {
		h.fail(c, "a execução", err)
		return r, false
	}
	return r, true
}

// rowFilter são os filtros das linhas de uma execução (query string).
type rowFilter struct {
	Sheet, Action, Object string
	Skip                  int32
}

func readFilter(c *gin.Context) rowFilter {
	skip, _ := strconv.ParseInt(c.Query("skip"), 10, 32)
	return rowFilter{Sheet: c.Query("planilha"), Action: c.Query("acao"), Object: strings.TrimSpace(c.Query("objeto")), Skip: int32(max(skip, 0))}
}

func (h *Handler) searchRows(c *gin.Context, run int64, f rowFilter) ([]store.ImportRow, error) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	return h.Store.SearchImportRows(ctx, store.SearchImportRowsParams{RunID: run, Sheet: f.Sheet, Action: f.Action, Object: f.Object, MaxRows: maxRows, Skip: f.Skip})
}

func (h *Handler) execucao(c *gin.Context) {
	r, ok := h.loadRun(c)
	if !ok {
		return
	}
	f := readFilter(c)
	rows, err := h.searchRows(c, runRows(r), f)
	if err != nil {
		h.fail(c, "as linhas", err)
		return
	}
	h.render(c, "execucao", map[string]any{"Run": r, "Rows": rows, "Filter": f, "Max": maxRows,
		"Sheets": []string{importer.SheetDevices, importer.SheetInterfaces, importer.SheetVLANs, importer.SheetIPs, importer.SheetLinks, importer.SheetUnresolved},
		"Actions": []string{importer.ActionCreate, importer.ActionUpdate, importer.ActionNotObserved, importer.ActionKeep,
			importer.ActionUnresolved, importer.ActionNotCabled}})
}

// linhas é o trecho da tabela trocado pelo htmx ao filtrar.
func (h *Handler) linhas(c *gin.Context) {
	r, ok := h.loadRun(c)
	if !ok {
		return
	}
	f := readFilter(c)
	rows, err := h.searchRows(c, runRows(r), f)
	if err != nil {
		h.fail(c, "as linhas", err)
		return
	}
	h.render(c, "linhas", map[string]any{"Run": r, "Rows": rows, "Filter": f, "Max": maxRows})
}

func (h *Handler) pendencias(c *gin.Context) {
	status := pendingStatus(c.DefaultQuery("status", "open"))
	ctx, cancel := queryCtx(c)
	defer cancel()
	items, err := h.Store.ListPendingItems(ctx, store.ListPendingItemsParams{Status: status, MaxItems: maxItems})
	if err != nil {
		h.fail(c, "as pendências", err)
		return
	}
	findings, err := h.Store.ListOpenFindings(ctx, maxItems)
	if err != nil {
		h.fail(c, "os findings", err)
		return
	}
	h.render(c, "pendencias", map[string]any{"Items": items, "Findings": findings, "Status": c.DefaultQuery("status", "open"), "Decide": h.Decider != nil && h.Manage != nil})
}

// pendingStatus traduz o filtro de status: "todas" (ou vazio) são todas.
func pendingStatus(s string) string {
	if s == "todas" {
		return ""
	}
	return s
}

// mudancas mostra o que a execução mais recente criou ou atualizou (ou
// criaria, em dry-run).
func (h *Handler) mudancas(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	runs, err := h.Store.ListImportRuns(ctx, 1)
	if err != nil {
		h.fail(c, "as execuções", err)
		return
	}
	data := map[string]any{}
	if len(runs) > 0 {
		var rows []store.ImportRow
		// Não observado: a tag porta-inativa entra ou sai (R5).
		for _, a := range []string{importer.ActionCreate, importer.ActionUpdate, importer.ActionNotObserved} {
			part, err := h.searchRows(c, runRows(runs[0]), rowFilter{Action: a})
			if err != nil {
				h.fail(c, "as mudanças", err)
				return
			}
			rows = append(rows, part...)
		}
		slices.SortFunc(rows, func(a, b store.ImportRow) int { return int(a.Seq - b.Seq) })
		data["Run"], data["Rows"], data["Max"] = runs[0], rows, maxRows
	}
	h.render(c, "mudancas", data)
}

// device é o que a página de equipamento mostra de um device.
type device struct {
	Map     store.IDMap
	Log     []store.ProvisioningLog
	Pending []store.PendingItem
	Rows    []store.ImportRow
	VLANs   []deviceVLAN
}

func (h *Handler) equipamento(c *gin.Context) {
	name := strings.TrimSpace(c.Query("nome"))
	data := map[string]any{"Name": name}
	if name == "" {
		h.render(c, "equipamento", data)
		return
	}
	ctx, cancel := queryCtx(c)
	defer cancel()
	maps, err := h.Store.DeviceIDMapsByName(ctx, name)
	if err != nil {
		h.fail(c, "os vínculos", err)
		return
	}
	runs, err := h.Store.ListImportRuns(ctx, 1)
	if err != nil {
		h.fail(c, "as execuções", err)
		return
	}
	// As VLANs são um complemento da página: sem elas, o resto aparece.
	paths, err := h.loadPaths(c)
	if err != nil {
		h.Log.ErrorContext(c.Request.Context(), "portal: os caminhos de VLAN do equipamento", "erro", err.Error())
	}
	var devices []device
	for i, m := range maps {
		if i == 10 {
			break // muitos parecidos: refine a busca
		}
		d := device{Map: m, VLANs: deviceVLANs(paths, m.CanonicalKey)}
		keys := []string{m.CanonicalKey}
		if m.NetboxID != nil {
			keys = append(keys, fmt.Sprintf("netbox-device:%d", *m.NetboxID))
			if d.Log, err = h.Store.ProvisioningLogByDevice(ctx, store.ProvisioningLogByDeviceParams{NetboxID: *m.NetboxID, MaxItems: 20}); err != nil {
				h.fail(c, "o provisionamento", err)
				return
			}
		}
		if d.Pending, err = h.Store.PendingItemsByObject(ctx, keys); err != nil {
			h.fail(c, "as pendências", err)
			return
		}
		if len(runs) > 0 {
			if d.Rows, err = h.Store.DeviceImportRows(ctx, store.DeviceImportRowsParams{RunID: runRows(runs[0]), Device: m.CanonicalKey, MaxRows: maxRows}); err != nil {
				h.fail(c, "as linhas", err)
				return
			}
		}
		devices = append(devices, d)
	}
	data["Devices"], data["More"] = devices, len(maps) > 10
	if len(runs) > 0 {
		data["Run"] = runs[0]
	}
	h.render(c, "equipamento", data)
}

func (h *Handler) apiStatus(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	jobs, err := h.Store.LatestJobs(ctx)
	if err != nil {
		h.fail(c, "os jobs", err)
		return
	}
	runs, err := h.Store.ListImportRuns(ctx, 10)
	if err != nil {
		h.fail(c, "as execuções", err)
		return
	}
	type jobJSON struct {
		Kind      string     `json:"kind"`
		State     string     `json:"state"`
		Finalized *time.Time `json:"finalized_at,omitempty"`
		LastError string     `json:"last_error,omitempty"`
	}
	type runJSON struct {
		ID       int64           `json:"id"`
		Trigger  string          `json:"trigger"`
		Mode     string          `json:"mode"`
		Started  time.Time       `json:"started_at"`
		Finished time.Time       `json:"finished_at"`
		Summary  json.RawMessage `json:"summary"`
	}
	out := struct {
		Version string    `json:"version"`
		Jobs    []jobJSON `json:"jobs"`
		Runs    []runJSON `json:"runs"`
	}{Version: h.Version, Jobs: []jobJSON{}, Runs: []runJSON{}}
	for _, j := range jobs {
		jj := jobJSON{Kind: j.Kind, State: j.State, LastError: j.LastError}
		if j.FinalizedAt.Valid {
			jj.Finalized = &j.FinalizedAt.Time
		}
		out.Jobs = append(out.Jobs, jj)
	}
	for _, r := range runs {
		out.Runs = append(out.Runs, runJSON{ID: r.ID, Trigger: r.Trigger, Mode: r.Mode, Started: r.StartedAt.Time, Finished: r.FinishedAt.Time, Summary: r.Summary})
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) apiPending(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	items, err := h.Store.ListPendingItems(ctx, store.ListPendingItemsParams{Status: pendingStatus(c.Query("status")), MaxItems: maxItems})
	if err != nil {
		h.fail(c, "as pendências", err)
		return
	}
	type itemJSON struct {
		ID        int64           `json:"id"`
		Kind      string          `json:"kind"`
		ObjectKey string          `json:"object_key"`
		Status    string          `json:"status"`
		Observed  json.RawMessage `json:"observed_value,omitempty"`
		Source    string          `json:"source"`
		FirstSeen time.Time       `json:"first_seen"`
		LastSeen  time.Time       `json:"last_seen"`
	}
	out := make([]itemJSON, 0, len(items))
	for _, i := range items {
		out = append(out, itemJSON{ID: i.ID, Kind: i.Kind, ObjectKey: i.ObjectKey, Status: i.Status, Observed: i.ObservedValue,
			Source: i.Source, FirstSeen: i.FirstSeen.Time, LastSeen: i.LastSeen.Time})
	}
	c.JSON(http.StatusOK, out)
}

// formatTime mostra um instante em UTC, ou "—".
func formatTime(t pgtype.Timestamptz) string {
	if !t.Valid {
		return "—"
	}
	return t.Time.UTC().Format("2006-01-02 15:04:05") + " UTC"
}

// prettyJSON mostra um jsonb em uma linha curta.
func prettyJSON(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return string(b)
	}
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		for _, x := range m {
			return fmt.Sprint(x)
		}
	}
	out, _ := json.Marshal(v)
	return string(out)
}

// summaryText resume o resumo de uma execução.
func summaryText(b []byte) string {
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	out := fmt.Sprintf("%v mudanças, %v gravadas, %v não gravadas, %v não resolvidos", m["mudancas"], m["gravadas"], m["nao_gravadas"], m["nao_resolvidos"])
	if sy, ok := m["sincronizacao"].(map[string]any); ok {
		out += fmt.Sprintf("; sincronização: %v criados, %v só no LibreNMS, %v só no Netdisco, %v em nenhuma, %v enfileirados",
			sy["criados"], sy["so_librenms"], sy["so_netdisco"], sy["em_nenhuma"], sy["enfileirados"])
		if e, ok := sy["erro"].(string); ok && e != "" {
			out += " (falha: " + e + ")"
		}
	}
	return out
}

// mapSite é o site pedido ao mapa: sem site, todos os POPs quando se pede
// uma VLAN (ela passa por vários) e, senão, o primeiro (loadMap).
func mapSite(c *gin.Context) string {
	site := c.Query("site")
	if site == "" && mapVLAN(c) > 0 {
		return topology.AllSites
	}
	return site
}

// mapVLAN é a VLAN a destacar no mapa (?vlan=N); 0 sem VLAN ou inválida.
func mapVLAN(c *gin.Context) int {
	v, err := strconv.Atoi(c.Query("vlan"))
	if err != nil || v < 1 || v > 4094 {
		return 0
	}
	return v
}

// loadMap monta o mapa do site a partir da última foto da topologia (M4.4).
// Sem site, o primeiro; topology.AllSites, todos. ok falso: ainda não há
// foto (nenhum ciclo completo rodou).
// snapshot devolve a última foto da topologia; ok falso: ainda não há foto.
func (h *Handler) snapshot(c *gin.Context) (topology.Snapshot, bool, error) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	h.snapMu.Lock()
	defer h.snapMu.Unlock()
	id, err := h.Store.LatestTopologySnapshotID(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return topology.Snapshot{}, false, nil
	}
	if err != nil {
		return topology.Snapshot{}, false, err
	}
	if id == h.snapID {
		return h.snap, true, nil
	}
	row, err := h.Store.LatestTopologySnapshot(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return topology.Snapshot{}, false, nil
	}
	if err != nil {
		return topology.Snapshot{}, false, err
	}
	snap, err := topology.ParseSnapshot(row.Payload)
	if err != nil {
		return topology.Snapshot{}, false, err
	}
	h.snapID, h.snap = row.ID, snap
	return snap, true, nil
}

func (h *Handler) loadMap(c *gin.Context, site string) (topology.Map, bool, error) {
	snap, ok, err := h.snapshot(c)
	if !ok || err != nil {
		return topology.Map{}, false, err
	}
	return topology.MapOf(snap, site), true, nil
}

func (h *Handler) mapa(c *gin.Context) {
	m, ok, err := h.loadMap(c, mapSite(c))
	if err != nil {
		h.fail(c, "a topologia", err)
		return
	}
	h.render(c, "mapa", map[string]any{"Map": m, "Found": ok, "VLAN": mapVLAN(c), "All": m.Site == topology.AllSites})
}

func (h *Handler) apiMap(c *gin.Context) {
	m, ok, err := h.loadMap(c, mapSite(c))
	switch {
	case err != nil:
		h.Log.ErrorContext(c.Request.Context(), "portal: a topologia", "erro", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"message": "erro ao ler a topologia; veja o log do serviço"})
	case !ok:
		c.JSON(http.StatusNotFound, gin.H{"message": "ainda não há foto da topologia: aguarde o próximo reconcile"})
	default:
		c.JSON(http.StatusOK, m)
	}
}

// apiMapDevice devolve o detalhe de um device (IP, MAC, interfaces e VLANs)
// a partir da última foto: é o que o inspetor do mapa mostra. Com foto=
// (o taken_at do mapa aberto), responde 409 se a foto já mudou, para o
// painel não misturar duas fotos.
func (h *Handler) apiMapDevice(c *gin.Context) {
	name := strings.TrimSpace(c.Query("nome"))
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "informe o device em ?nome="})
		return
	}
	snap, ok, err := h.snapshot(c)
	if err != nil {
		h.Log.ErrorContext(c.Request.Context(), "portal: detalhe do device", "erro", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"message": "erro ao ler a topologia; veja o log do serviço"})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"message": "ainda não há foto da topologia: aguarde o próximo reconcile"})
		return
	}
	if f := c.Query("foto"); f != "" {
		t, err := time.Parse(time.RFC3339Nano, f)
		if err != nil || !t.Equal(snap.TakenAt) {
			c.JSON(http.StatusConflict, gin.H{"message": "a topologia mudou desde que o mapa foi aberto: recarregue a página"})
			return
		}
	}
	d, ok := snap.Device(name)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"message": "device fora da última foto da topologia"})
		return
	}
	c.JSON(http.StatusOK, d)
}
