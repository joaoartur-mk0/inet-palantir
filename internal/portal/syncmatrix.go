package portal

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// syncCell é a situação de um device num sistema: em dia ou o motivo da
// diferença.
type syncCell struct {
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

// syncRow é uma linha da matriz de sincronização (M4.17, R0).
type syncRow struct {
	RegistryID int64              `json:"registry_id"`
	Label      string             `json:"device"`
	IP         string             `json:"mgmt_ip"`
	NetBoxID   int32              `json:"netbox_id,omitempty"`
	Palantir   syncCell           `json:"palantir"`
	NetBox     syncCell           `json:"netbox"`
	LibreNMS   syncCell           `json:"librenms"`
	Netdisco   syncCell           `json:"netdisco"`
	Synced     bool               `json:"synced"`
	CheckedAt  pgtype.Timestamptz `json:"-"`
}

// syncPage são os dados da página Sincronização.
type syncPage struct {
	Rows   []syncRow
	Total  int
	Synced int
	// Different é quantos têm alguma diferença.
	Different int
	Outside   []store.ListInventoryOutsideRegistryRow
	// Diffs: mostrar só os devices com diferença.
	Diffs bool
	// DeviceAuth é o estado do device_auth do Netdisco (ADR 0011).
	DeviceAuth deviceAuthBox
}

// deviceAuthBox é o quadro do device_auth na página Sincronização.
type deviceAuthBox struct {
	Enabled bool
	// State é a última rodada do netdisco_auth; nil: nenhuma ainda.
	State *store.NetdiscoAuthState
}

func (h *Handler) registerSync(g *gin.RouterGroup) {
	g.GET("/sincronizacao", h.sincronizacao)
	g.GET("/api/v1/sync-matrix", h.apiSyncMatrix)
}

// syncMatrix lê a matriz, com as diferenças primeiro.
func (h *Handler) syncMatrix(c *gin.Context) (syncPage, error) {
	ctx, cancel := queryCtx(c)
	defer cancel()
	rows, err := h.Store.ListSyncMatrix(ctx, maxRows)
	if err != nil {
		return syncPage{}, err
	}
	outside, err := h.Store.ListInventoryOutsideRegistry(ctx, maxRows)
	if err != nil {
		return syncPage{}, err
	}
	states, err := h.Store.GetNetdiscoAuthState(ctx)
	if err != nil {
		return syncPage{}, err
	}
	p := syncPage{Outside: outside, Total: len(rows)}
	p.DeviceAuth.Enabled = h.DeviceAuth != nil && h.DeviceAuth()
	if len(states) > 0 {
		p.DeviceAuth.State = &states[0]
	}
	for _, r := range rows {
		row := matrixRow(r)
		if p.DeviceAuth.Enabled {
			withDeviceAuth(&row, r)
		}
		if row.Synced {
			p.Synced++
		}
		p.Rows = append(p.Rows, row)
	}
	p.Different = p.Total - p.Synced
	slices.SortStableFunc(p.Rows, func(a, b syncRow) int {
		switch {
		case a.Synced == b.Synced:
			return 0
		case !a.Synced:
			return -1
		}
		return 1
	})
	return p, nil
}

func (h *Handler) sincronizacao(c *gin.Context) {
	p, err := h.syncMatrix(c)
	if err != nil {
		h.fail(c, "a matriz de sincronização", err)
		return
	}
	if c.Query("diferencas") == "1" {
		p.Diffs = true
		p.Rows = slices.DeleteFunc(p.Rows, func(r syncRow) bool { return r.Synced })
	}
	h.render(c, "sincronizacao", p)
}

func (h *Handler) apiSyncMatrix(c *gin.Context) {
	p, err := h.syncMatrix(c)
	if err != nil {
		h.fail(c, "a matriz de sincronização", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"total": p.Total, "synced": p.Synced, "devices": p.Rows, "outside_registry": len(p.Outside)})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// matrixRow compara o cadastro com o que o último provisionamento viu do
// device em cada sistema. O inventário é gravado a cada provisionamento e
// a cada reconcile; a matriz não lê as ferramentas a cada acesso.
func matrixRow(r store.ListSyncMatrixRow) syncRow {
	row := syncRow{RegistryID: r.RegistryID, IP: r.MgmtIp.String(), Label: deref(r.RegistryName), CheckedAt: r.CheckedAt}
	if row.Label == "" {
		row.Label = "DEV-" + strings.NewReplacer(".", "-", ":", "-").Replace(row.IP)
	}
	retired := r.RetiredAt.Valid
	row.Palantir = syncCell{OK: true, Text: "ativo"}
	if retired {
		row.Palantir.Text = "retirado"
	}
	if !r.Monitored {
		row.Palantir.Text += ", sem monitorar"
	}

	state := deref(r.State)
	switch {
	case r.NetboxID == nil:
		row.NetBox = syncCell{Text: "ainda não criado: veja Pendências"}
	case r.State == nil:
		row.NetBoxID = *r.NetboxID
		row.NetBox = syncCell{Text: fmt.Sprintf("device %d sem leitura no inventário: rode o reconcile", *r.NetboxID)}
	case state == provision.StateDeleted:
		row.NetBoxID = *r.NetboxID
		row.NetBox = syncCell{Text: "ausente no NetBox: o próximo ciclo o recria"}
	default:
		row.NetBoxID = *r.NetboxID
		row.NetBox = netboxCell(r, retired)
	}

	switch {
	case !row.NetBox.OK:
		pending := syncCell{Text: "depende do NetBox"}
		row.LibreNMS, row.Netdisco = pending, pending
	case retired:
		row.LibreNMS = syncCell{OK: true, Text: "fora (retirado): " + deref(r.Librenms)}
		row.Netdisco = syncCell{OK: true, Text: "fora (retirado)"}
	case !r.Monitored:
		row.LibreNMS = syncCell{OK: true, Text: "fora (sem monitorar)"}
		row.Netdisco = syncCell{OK: true, Text: "fora (sem monitorar)"}
	default:
		row.LibreNMS, row.Netdisco = toolCells(r)
	}
	row.Synced = row.Palantir.OK && row.NetBox.OK && row.LibreNMS.OK && row.Netdisco.OK
	return row
}

// netboxCell confere nome, IP primário e status do device do NetBox.
func netboxCell(r store.ListSyncMatrixRow, retired bool) syncCell {
	var diffs []string
	nbName := deref(r.NetboxName)
	if name := deref(r.RegistryName); name != "" && name != nbName {
		diffs = append(diffs, fmt.Sprintf("nome %s ≠ cadastro %s", nbName, name))
	}
	switch {
	case r.PrimaryIp == nil:
		diffs = append(diffs, "sem IP primário")
	case *r.PrimaryIp != r.MgmtIp:
		diffs = append(diffs, fmt.Sprintf("IP primário %s ≠ cadastro %s", r.PrimaryIp, r.MgmtIp))
	}
	status := deref(r.NetboxStatus)
	switch {
	case retired && status != provision.StatusDecommissioning:
		diffs = append(diffs, "status "+status+" (cadastro retirado)")
	case !retired && status != provision.StatusActive:
		diffs = append(diffs, "status "+status)
	}
	if len(diffs) > 0 {
		return syncCell{Text: strings.Join(diffs, "; ") + ": o próximo ciclo corrige"}
	}
	return syncCell{OK: true, Text: nbName}
}

// toolCells é a situação no LibreNMS e no Netdisco de um device ativo e
// monitorado, com os motivos do inventário.
func toolCells(r store.ListSyncMatrixRow) (libre, nd syncCell) {
	why := strings.Join(r.Reasons, "; ")
	ls := deref(r.Librenms)
	if ls == "ativo" {
		libre = syncCell{OK: true, Text: "ativo"}
		if r.LibrenmsID != nil {
			libre.Text = fmt.Sprintf("ativo (#%d)", *r.LibrenmsID)
		}
	} else {
		libre = syncCell{Text: orText(ls, "ausente")}
	}
	if r.NetdiscoKnown != nil && *r.NetdiscoKnown {
		nd = syncCell{OK: true, Text: "conhecido"}
	} else {
		nd = syncCell{Text: "ausente"}
		if job := deref(r.NetdiscoJob); job != "" {
			nd.Text += " (" + job + ")"
		}
	}
	state := deref(r.State)
	for _, cell := range []*syncCell{&libre, &nd} {
		if !cell.OK {
			cell.Text += " — " + state
			if why != "" {
				cell.Text += ": " + why
			}
		}
	}
	return libre, nd
}

// deviceAuthText é a situação da entrada do device no device_auth do
// Netdisco (coluna device_auth da matriz).
var deviceAuthText = map[string]string{
	"em_dia":              "credencial no device_auth em dia",
	"aguardando_reinicio": "credencial gravada no device_auth, aguardando o reinício do Netdisco",
	"desatualizada":       "credencial do device_auth desatualizada: o netdisco_auth regrava",
	"ausente":             "sem entrada no device_auth: o netdisco_auth grava",
	"sem_snmp":            "sem credencial SNMP no cadastro",
	"snmp_v3":             "SNMP v3: fora do device_auth (só community; entrada manual)",
}

// withDeviceAuth junta à célula do Netdisco a situação da credencial do
// device no device_auth, quando o Palantir o mantém. Só o device ativo e
// monitorado precisa dela; a diferença tira o device de "igual".
func withDeviceAuth(row *syncRow, r store.ListSyncMatrixRow) {
	if r.RetiredAt.Valid || !r.Monitored || !row.NetBox.OK {
		return
	}
	text := orText(deviceAuthText[r.DeviceAuth], r.DeviceAuth)
	row.Netdisco.Text += " · " + text
	switch r.DeviceAuth {
	case "em_dia", "sem_snmp", "snmp_v3":
	default:
		row.Netdisco.OK = false
		row.Synced = false
	}
}

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
