package portal

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
)

// cadastroPage são os dados da página de devices do portal (M4.8).
type cadastroPage struct {
	Rows []DeviceRow
	// NewForm só para o approver; ChoicesErr diz por que o formulário
	// não pôde ser montado.
	NewForm    *cadastroForm
	ChoicesErr string
}

// cadastroForm é o formulário (novo ou edição) com as opções.
type cadastroForm struct {
	Row     DeviceRow // ID 0: novo
	Choices DeviceChoices
}

// registerCadastro liga as páginas do cadastro: a lista para todos, as
// ações só para o approver, com o token CSRF.
func (h *Handler) registerCadastro(g *gin.RouterGroup) {
	g.GET("/cadastro", h.cadastro)
	a := g.Group("/", api.RequireApprover())
	m := h.Manage
	a.POST("/cadastro", m.requireCSRF(false), h.cadastroAction(func(ctx context.Context, _ int64, user string, c *gin.Context) (string, error) {
		return h.Devices.Create(ctx, deviceInput(c), user)
	}, false))
	a.GET("/cadastro/:id/editar", h.cadastroEdit)
	a.POST("/cadastro/:id", m.requireCSRF(false), h.cadastroAction(func(ctx context.Context, id int64, user string, c *gin.Context) (string, error) {
		return h.Devices.Update(ctx, id, deviceInput(c), user)
	}, true))
	a.POST("/cadastro/:id/excluir", m.requireCSRF(false), h.cadastroAction(func(ctx context.Context, id int64, user string, c *gin.Context) (string, error) {
		return h.Devices.Delete(ctx, id, c.PostForm("confirmar"), user)
	}, true))
	a.POST("/cadastro/:id/retirar", m.requireCSRF(false), h.cadastroAction(func(ctx context.Context, id int64, user string, _ *gin.Context) (string, error) {
		return h.Devices.Retire(ctx, id, user)
	}, true))
}

// deviceInput lê o formulário do device.
func deviceInput(c *gin.Context) DeviceInput {
	return DeviceInput{IP: c.PostForm("ip"), Name: c.PostForm("nome"), Platform: c.PostForm("platform"), Model: c.PostForm("modelo"),
		Site: c.PostForm("site"), Role: c.PostForm("role"), Profile: c.PostForm("perfil"), Description: c.PostForm("descricao"),
		Monitored: c.PostForm("monitorar") == "1"}
}

func (h *Handler) cadastro(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), queryLimit)
	defer cancel()
	rows, err := h.Devices.List(ctx)
	if err != nil {
		h.fail(c, "devices do portal", err)
		return
	}
	p := cadastroPage{Rows: rows}
	if _, role := api.CurrentUser(c); role == api.RoleApprover {
		if ch, err := h.deviceChoices(c); err != nil {
			p.ChoicesErr = "não foi possível ler sites e roles do NetBox; veja o log do serviço"
		} else {
			p.NewForm = &cadastroForm{Choices: ch}
		}
	}
	h.render(c, "cadastro", p)
}

func (h *Handler) deviceChoices(c *gin.Context) (DeviceChoices, error) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), choicesTimeout)
	defer cancel()
	ch, err := h.Devices.Choices(ctx)
	if err != nil {
		h.Log.ErrorContext(c.Request.Context(), "portal: opções do cadastro de devices", "erro", err.Error())
	}
	return ch, err
}

// cadastroEdit é o trecho com o formulário de edição do cadastro :id.
func (h *Handler) cadastroEdit(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		message(c, http.StatusBadRequest, "cadastro inválido")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), queryLimit)
	defer cancel()
	row, err := h.Devices.Get(ctx, id)
	var de *DecisionError
	switch {
	case errors.As(err, &de):
		message(c, de.Status, de.Msg)
		return
	case err != nil:
		h.fail(c, "cadastro do portal", err)
		return
	}
	ch, err := h.deviceChoices(c)
	if err != nil {
		message(c, http.StatusBadGateway, "não foi possível ler sites e roles do NetBox")
		return
	}
	h.pageFragment(c, "cadastro", "cadastro_form", cadastroForm{Row: row, Choices: ch})
}

// cadastroAction responde com a mensagem da ação (trecho para o htmx).
func (h *Handler) cadastroAction(act decision, withID bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var id int64
		if withID {
			var err error
			if id, err = strconv.ParseInt(c.Param("id"), 10, 64); err != nil || id <= 0 {
				message(c, http.StatusBadRequest, "cadastro inválido")
				return
			}
		}
		user, _ := api.CurrentUser(c)
		msg, err := act(c.Request.Context(), id, user, c)
		var de *DecisionError
		switch {
		case errors.As(err, &de):
			message(c, de.Status, de.Msg)
		case err != nil:
			h.Log.ErrorContext(c.Request.Context(), "portal: cadastro de device", "cadastro", id, "usuario", user, "rota", c.FullPath(), "erro", err.Error())
			message(c, http.StatusInternalServerError, "a ação falhou; veja o log do serviço")
		default:
			message(c, http.StatusOK, msg)
		}
	}
}

// pageFragment executa um trecho definido no template de uma página.
func (h *Handler) pageFragment(c *gin.Context, page, name string, data any) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	if err := h.pages[page].ExecuteTemplate(c.Writer, name, data); err != nil {
		h.Log.ErrorContext(c.Request.Context(), "trecho do portal", "trecho", name, "erro", err.Error())
	}
}
