package portal

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// EnqueueProvision pede o provisionamento de um device (job
// provision_device); false quando já há um na fila.
type EnqueueProvision func(ctx context.Context, netboxID int) (bool, error)

// inventoryStates é a ordem dos filtros da página Provisionamento.
var inventoryStates = []string{
	provision.StateFailed, provision.StateBlocked, provision.StateWaiting, provision.StateDryRun,
	provision.StateProvisioned, provision.StateLeaving, provision.StateUnmonitored, provision.StateInactive,
	provision.StateDeleted,
}

// notRetryable são os estados em que provisionar não faz sentido: a
// mudança é no NetBox (tag monitorar ou status), não no Palantir.
var notRetryable = []string{provision.StateUnmonitored, provision.StateInactive, provision.StateDeleted}

// inventoryStateClass é a cor do selo de cada estado.
func inventoryStateClass(state string) string {
	switch state {
	case provision.StateProvisioned:
		return "ok"
	case provision.StateFailed, provision.StateBlocked:
		return "erro"
	case provision.StateWaiting, provision.StateDryRun, provision.StateLeaving:
		return "aviso"
	}
	return ""
}

// retryableState diz se o botão "Tentar agora" aparece para o estado.
func retryableState(state string) bool { return !slices.Contains(notRetryable, state) }

// stateCount é um filtro com o total de devices no estado.
type stateCount struct {
	State string
	N     int32
}

// provisioningPage são os dados da página Provisionamento (M4.11).
type provisioningPage struct {
	State  string // filtro atual; "" mostra todos
	Total  int32
	Counts []stateCount
	Rows   []store.DeviceInventory
	Retry  bool // botão "Tentar agora" ligado
}

func (h *Handler) registerProvisioning(g *gin.RouterGroup) {
	g.GET("/provisionamento", h.provisionamento)
	g.GET("/api/v1/provisioning", h.apiProvisioning)
	if h.Manage == nil || h.Enqueue == nil {
		return
	}
	a := g.Group("/", api.RequireApprover())
	a.POST("/provisionamento/:id/tentar", h.Manage.requireCSRF(false), h.retryProvision(false))
	a.POST("/api/v1/provisioning/:id/retry", h.Manage.requireCSRF(true), h.retryProvision(true))
}

// inventoryFilter lê o filtro de estado; um valor desconhecido mostra todos.
func inventoryFilter(c *gin.Context) *string {
	s := c.Query("estado")
	if s == "" {
		s = c.Query("state")
	}
	if !slices.Contains(inventoryStates, s) {
		return nil
	}
	return &s
}

func (h *Handler) provisionamento(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	state := inventoryFilter(c)
	rows, err := h.Store.ListDeviceInventory(ctx, store.ListDeviceInventoryParams{State: state, MaxRows: maxRows})
	if err != nil {
		h.fail(c, "o inventário de provisionamento", err)
		return
	}
	counts, err := h.Store.CountDeviceInventory(ctx)
	if err != nil {
		h.fail(c, "o inventário de provisionamento", err)
		return
	}
	p := provisioningPage{Rows: rows, Retry: h.Manage != nil && h.Enqueue != nil}
	if state != nil {
		p.State = *state
	}
	byState := map[string]int32{}
	for _, r := range counts {
		byState[r.State] = r.N
		p.Total += r.N
	}
	for _, s := range inventoryStates {
		p.Counts = append(p.Counts, stateCount{State: s, N: byState[s]})
	}
	h.render(c, "provisionamento", p)
}

func (h *Handler) apiProvisioning(c *gin.Context) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	rows, err := h.Store.ListDeviceInventory(ctx, store.ListDeviceInventoryParams{State: inventoryFilter(c), MaxRows: maxRows})
	if err != nil {
		h.fail(c, "o inventário de provisionamento", err)
		return
	}
	type rowJSON struct {
		NetBoxID      int32      `json:"netbox_id"`
		Name          string     `json:"name"`
		PrimaryIP     string     `json:"primary_ip,omitempty"`
		Platform      string     `json:"platform,omitempty"`
		NetBoxStatus  string     `json:"netbox_status,omitempty"`
		Monitored     bool       `json:"monitored"`
		State         string     `json:"state"`
		Reasons       []string   `json:"reasons"`
		LibreNMS      string     `json:"librenms"`
		LibreNMSID    *int32     `json:"librenms_id,omitempty"`
		NetdiscoKnown bool       `json:"netdisco_known"`
		NetdiscoJob   string     `json:"netdisco_job,omitempty"`
		Mode          string     `json:"mode"`
		Attempts      int32      `json:"attempts"`
		LastAttemptAt *time.Time `json:"last_attempt_at,omitempty"`
		NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
		StateSince    time.Time  `json:"state_since"`
	}
	opt := func(t time.Time, ok bool) *time.Time {
		if !ok {
			return nil
		}
		return &t
	}
	out := make([]rowJSON, 0, len(rows))
	for _, r := range rows {
		j := rowJSON{NetBoxID: r.NetboxID, Name: r.Name, Platform: r.Platform, NetBoxStatus: r.NetboxStatus, Monitored: r.Monitored,
			State: r.State, Reasons: r.Reasons, LibreNMS: r.Librenms, LibreNMSID: r.LibrenmsID, NetdiscoKnown: r.NetdiscoKnown,
			NetdiscoJob: r.NetdiscoJob, Mode: r.Mode, Attempts: r.Attempts, LastAttemptAt: opt(r.LastAttemptAt.Time, r.LastAttemptAt.Valid),
			NextAttemptAt: opt(r.NextAttemptAt.Time, r.NextAttemptAt.Valid), StateSince: r.StateSince.Time}
		if r.PrimaryIp != nil {
			j.PrimaryIP = r.PrimaryIp.String()
		}
		if j.Reasons == nil {
			j.Reasons = []string{}
		}
		out = append(out, j)
	}
	c.JSON(http.StatusOK, out)
}

// retryProvision enfileira o provision_device de um device do inventário
// ("Tentar agora"). O job respeita o modes.provision (R2) e as regras R7.
func (h *Handler) retryProvision(asJSON bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		reply := func(code int, msg string) {
			if asJSON {
				c.JSON(code, gin.H{"message": msg})
				return
			}
			message(c, code, msg)
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 32)
		if err != nil || id <= 0 {
			reply(http.StatusBadRequest, "device inválido")
			return
		}
		user, _ := api.CurrentUser(c)
		ctx, cancel := queryCtx(c)
		defer cancel()
		inv, err := h.Store.GetDeviceInventory(ctx, int32(id)) // #nosec G115 -- ParseInt com 32 bits acima
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			reply(http.StatusNotFound, "device fora do inventário de provisionamento")
			return
		case err != nil:
			h.Log.ErrorContext(c.Request.Context(), "portal: inventário de provisionamento", "netbox_id", id, "erro", err.Error())
			reply(http.StatusInternalServerError, "não foi possível ler o inventário; veja o log do serviço")
			return
		}
		if slices.Contains(notRetryable, inv.State) {
			reply(http.StatusConflict, inv.Name+" está "+inv.State+": a mudança é no NetBox (tag monitorar ou status), não aqui")
			return
		}
		queued, err := h.Enqueue(ctx, int(id))
		if err != nil {
			h.Log.ErrorContext(c.Request.Context(), "portal: tentar provisionar agora", "netbox_id", id, "usuario", user, "erro", err.Error())
			reply(http.StatusInternalServerError, "não foi possível pedir o provisionamento; veja o log do serviço")
			return
		}
		h.Log.InfoContext(c.Request.Context(), "portal: provisionamento pedido", "netbox_id", id, "device", inv.Name, "usuario", user, "novo", queued)
		if !queued {
			reply(http.StatusOK, "já há um provisionamento de "+inv.Name+" na fila")
			return
		}
		reply(http.StatusOK, "provisionamento de "+inv.Name+" pedido; atualize a página em instantes")
	}
}
