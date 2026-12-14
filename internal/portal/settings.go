package portal

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/api"
	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// SettingsStore lê e grava os grupos de configuração guardados no banco
// (config_storage: database, M4.10). Nada aqui tem segredo (R10): os
// segredos só aparecem no histórico, com nome, ação, autor e data.
type SettingsStore interface {
	Settings(ctx context.Context) ([]Setting, error)
	// Save valida a configuração inteira com o grupo novo e grava; um
	// valor recusado volta embrulhado em ErrSettingInvalid, com a causa
	// legível para o operador.
	Save(ctx context.Context, key, value, user string) error
	SettingHistory(ctx context.Context, limit int) ([]SettingChange, error)
	SecretHistory(ctx context.Context, limit int) ([]SecretChange, error)
}

// ErrSettingInvalid marca um valor recusado pela validação: nada foi
// gravado.
var ErrSettingInvalid = errors.New("configuração inválida")

// Setting é um grupo de configuração como está no banco.
type Setting struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
	// Restart descreve o que do grupo só vale ao reiniciar; vazio quando
	// tudo vale no ciclo seguinte.
	Restart string `json:"restart,omitempty"`
}

// SettingChange é uma troca de configuração, com o valor gravado.
type SettingChange struct {
	Key, Value, ChangedBy string
	ChangedAt             time.Time
}

// SecretChange é uma troca de segredo, sem o valor (R10).
type SecretChange struct {
	Name, Action, ChangedBy string
	ChangedAt               time.Time
}

// historyRows é quantas trocas a gerência mostra.
const historyRows = 30

// maxSettingLen limita o trecho YAML recebido.
const maxSettingLen = 64 << 10

// RestartNote descreve o que do grupo key só vale ao reiniciar.
func RestartNote(key string) string {
	all, fields := config.SettingRestart(key)
	switch {
	case all:
		return "vale ao reiniciar"
	case len(fields) > 0:
		return strings.Join(fields, " e ") + " valem ao reiniciar; o resto, no ciclo seguinte"
	}
	return ""
}

type settingsSection struct {
	On       bool
	Err      string
	Settings []Setting
	History  []SettingChange
	Secrets  []SecretChange
}

// settingsPage lê o que a seção Configurações mostra.
func (m *Manage) settingsPage(ctx context.Context) settingsSection {
	if m.Settings == nil {
		return settingsSection{}
	}
	s := settingsSection{On: true}
	ctx, cancel := context.WithTimeout(ctx, queryLimit)
	defer cancel()
	var err error
	if s.Settings, err = m.Settings.Settings(ctx); err == nil {
		if s.History, err = m.Settings.SettingHistory(ctx, historyRows); err == nil {
			s.Secrets, err = m.Settings.SecretHistory(ctx, historyRows)
		}
	}
	if err != nil {
		m.Log.ErrorContext(ctx, "portal: ler configurações do banco", "erro", err.Error())
		s.Err = "não foi possível ler as configurações do banco; veja o log do serviço"
	}
	return s
}

// saveSetting grava um grupo e devolve a mensagem para o operador. Os
// grupos lidos só na subida reiniciam o serviço quando há Restart.
func (m *Manage) saveSetting(c *gin.Context, key, value string) (string, int) {
	ctx := c.Request.Context()
	user, _ := api.CurrentUser(c)
	switch {
	case m.Settings == nil:
		return "configurações no config.yaml (config_storage: file): edite o arquivo e reinicie o serviço", http.StatusServiceUnavailable
	case !slices.Contains(config.SettingKeys(), key):
		return "configuração desconhecida", http.StatusBadRequest
	case strings.TrimSpace(value) == "":
		return "informe o valor", http.StatusBadRequest
	case len(value) > maxSettingLen:
		return "valor longo demais", http.StatusBadRequest
	}
	sctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	if err := m.Settings.Save(sctx, key, value, user); err != nil {
		if errors.Is(err, ErrSettingInvalid) {
			m.Log.WarnContext(ctx, "portal: configuração recusada", "usuario", user, "chave", key, "erro", err.Error())
			return "nada foi gravado: " + err.Error(), http.StatusBadRequest
		}
		m.Log.ErrorContext(ctx, "portal: gravar configuração", "usuario", user, "chave", key, "erro", err.Error())
		return "não foi possível gravar a configuração; veja o log do serviço", http.StatusInternalServerError
	}
	m.Log.InfoContext(ctx, "configuração trocada pelo portal", "usuario", user, "chave", key)
	all, _ := config.SettingRestart(key)
	switch {
	case all && m.Restart != nil:
		m.restart(ctx, user)
		return fmt.Sprintf("%s gravada; o Palantir reinicia em instantes para usá-la", key), http.StatusOK
	case all:
		return fmt.Sprintf("%s gravada; reinicie o serviço para usá-la", key), http.StatusOK
	}
	if note := RestartNote(key); note != "" {
		return fmt.Sprintf("%s gravada: %s", key, note), http.StatusOK
	}
	return fmt.Sprintf("%s gravada; vale no ciclo seguinte", key), http.StatusOK
}

func (m *Manage) settingForm(c *gin.Context) {
	msg, code := m.saveSetting(c, c.PostForm("chave"), c.PostForm("valor"))
	message(c, code, msg)
}

func (m *Manage) settingsAPI(c *gin.Context) {
	if m.Settings == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "configurações no config.yaml (config_storage: file)"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), queryLimit)
	defer cancel()
	list, err := m.Settings.Settings(ctx)
	if err != nil {
		m.Log.ErrorContext(ctx, "portal: ler configurações do banco", "erro", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"message": "não foi possível ler as configurações; veja o log do serviço"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"settings": list})
}

func (m *Manage) putSettingAPI(c *gin.Context) {
	var body struct {
		Value *string `json:"value"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*maxSettingLen)
	if err := c.ShouldBindJSON(&body); err != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": `corpo esperado: {"value": "<trecho YAML do grupo>"}`})
		return
	}
	msg, code := m.saveSetting(c, c.Param("key"), *body.Value)
	c.JSON(code, gin.H{"message": msg})
}
