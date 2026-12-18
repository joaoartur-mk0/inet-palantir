package portal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/importer"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
)

// choicesTimeout é o prazo da leitura de sites e roles do NetBox.
const choicesTimeout = 30 * time.Second

// Kinds com ação além da exceção (M4.3).
func approvable(kind string) bool {
	return slices.Contains([]string{importer.UnresolvedNoSite, importer.UnresolvedNoRole, importer.UnresolvedDiscovered}, kind)
}

func retryable(kind string) bool { return kind == provision.PendingFailed }

// decision é uma ação sobre a pendência :id.
type decision func(ctx context.Context, id int64, user string, c *gin.Context) (string, error)

// registerDecisions liga as decisões ao grupo do approver: as rotas do
// portal (trecho HTML para o htmx) e as da API JSON.
func (m *Manage) registerDecisions(a *gin.RouterGroup, h *Handler) {
	d := h.Decider
	actions := map[string]decision{
		"approve": func(ctx context.Context, id int64, user string, c *gin.Context) (string, error) {
			a, err := approveChoice(c)
			if err != nil {
				return "", err
			}
			return d.Approve(ctx, id, user, a)
		},
		"exception": func(ctx context.Context, id int64, user string, _ *gin.Context) (string, error) {
			return d.Exception(ctx, id, user)
		},
		"reopen": func(ctx context.Context, id int64, user string, _ *gin.Context) (string, error) {
			return d.Reopen(ctx, id, user)
		},
		"retry": func(ctx context.Context, id int64, user string, _ *gin.Context) (string, error) {
			return d.Retry(ctx, id, user)
		},
	}
	for name, act := range actions {
		a.POST("/pendencias/:id/"+name, m.requireCSRF(false), m.decide(act, false))
		a.POST("/api/v1/pending/:id/"+name, m.requireCSRF(true), m.decide(act, true))
	}
	a.GET("/pendencias/:id/aprovar", func(c *gin.Context) { m.approveForm(c, h) })
}

func (m *Manage) decide(act decision, asJSON bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		reply := func(code int, msg string) {
			if asJSON {
				c.JSON(code, gin.H{"message": msg})
				return
			}
			message(c, code, msg)
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			reply(http.StatusBadRequest, "pendência inválida")
			return
		}
		user, _ := api.CurrentUser(c)
		msg, err := act(c.Request.Context(), id, user, c)
		var de *DecisionError
		switch {
		case errors.As(err, &de):
			reply(de.Status, de.Msg)
		case err != nil:
			m.Log.ErrorContext(c.Request.Context(), "portal: decisão sobre pendência", "pendencia", id, "usuario", user, "rota", c.FullPath(), "erro", err.Error())
			reply(http.StatusInternalServerError, "a decisão falhou; veja o log do serviço")
		default:
			reply(http.StatusOK, msg)
		}
	}
}

// approveForm é o trecho com a escolha de site e role.
func (m *Manage) approveForm(c *gin.Context, h *Handler) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		message(c, http.StatusBadRequest, "pendência inválida")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), choicesTimeout)
	defer cancel()
	sites, roles, err := h.Decider.Choices(ctx)
	if err != nil {
		m.Log.ErrorContext(c.Request.Context(), "portal: sites e roles do netbox", "erro", err.Error())
		message(c, http.StatusBadGateway, "não foi possível ler sites e roles do NetBox")
		return
	}
	h.fragment(c, "aprovar", map[string]any{"ID": id, "Sites": sites, "Roles": roles})
}

// approveChoice lê site, role e credenciais do formulário (portal) ou, com
// Content-Type application/json (API), do corpo {"site": "...", "role":
// "...", "snmp_community": "..."}.
func approveChoice(c *gin.Context) (Approval, error) {
	if mt, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type")); mt != "application/json" {
		return Approval{Site: c.PostForm("site"), Role: c.PostForm("role"), Creds: credentialBlocks(c)}, nil
	}
	var body struct {
		Site string `json:"site"`
		Role string `json:"role"`
		// SNMPCommunity é a comunidade SNMP v2c do device descoberto.
		SNMPCommunity string `json:"snmp_community"`
	}
	// Corpo vazio é escolha vazia: o Approve diz o que falta.
	if err := json.NewDecoder(io.LimitReader(c.Request.Body, 4096)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return Approval{}, &DecisionError{Status: http.StatusBadRequest, Msg: "corpo JSON inválido: use {\"site\": \"...\", \"role\": \"...\", \"snmp_community\": \"...\"}"}
	}
	a := Approval{Site: body.Site, Role: body.Role}
	if body.SNMPCommunity != "" {
		a.Creds.SNMP = &BlockInput{Option: "v2c", Secret: body.SNMPCommunity}
	}
	return a, nil
}
