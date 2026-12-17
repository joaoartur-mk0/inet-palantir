package portal

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// Estados de um cadastro do portal.
const (
	DeviceStatePending = "pendente" // gravado, ainda sem device no NetBox
	DeviceStateCreated = "criado"
	DeviceStateRetired = "retirado"
)

// DeviceInput é o formulário de um device do portal (M4.8). Obrigatórios:
// IP e perfil de credencial com pelo menos uma forma de conexão.
type DeviceInput struct {
	IP, Name, Platform, Model, Site, Role, Profile, Description string
	// Monitored: levar ao LibreNMS e ao Netdisco (tag monitorar na
	// criação, M4.11).
	Monitored bool
}

// DeviceRow é um cadastro do portal como a página o mostra.
type DeviceRow struct {
	ID int64
	DeviceInput
	NetBoxID int
	State    string
	// Label é o nome que o operador digita para confirmar a exclusão.
	Label string
	// Origin é de onde o cadastro veio: portal, netbox (adotado) ou
	// descoberto (aprovado da fila de descobertos).
	Origin                          string
	CreatedBy, UpdatedBy, RetiredBy string
	UpdatedAt                       pgtype.Timestamptz
}

// DeviceChoices são as opções do formulário.
type DeviceChoices struct {
	Sites, Roles []Choice
	Platforms    []string
	// Profiles são os nomes dos perfis de credencial carregados pelo serve.
	Profiles []string
}

// DeviceManager cria, edita e retira os devices do portal, no modo
// modes.approve_pending (R2). Cada ação devolve a mensagem para o operador;
// um *DecisionError diz por que ela não se aplica.
type DeviceManager interface {
	List(ctx context.Context) ([]DeviceRow, error)
	Get(ctx context.Context, id int64) (DeviceRow, error)
	Choices(ctx context.Context) (DeviceChoices, error)
	Create(ctx context.Context, in DeviceInput, user string) (string, error)
	// Update muda o cadastro. Num device já criado, nome, site, role, IP e
	// modelo não mudam pelo portal (R5): só perfil, platform e descrição.
	Update(ctx context.Context, id int64, in DeviceInput, user string) (string, error)
	// Retire passa o device para decommissioning (nunca apaga, R4) e tira
	// o cadastro da fonte portal.
	Retire(ctx context.Context, id int64, user string) (string, error)
	// Delete exclui o device do cadastro, do NetBox, do LibreNMS e do
	// Netdisco (R4, ADR 0010). confirm é o nome do device digitado pelo
	// operador; sem ele igual, nada é feito.
	Delete(ctx context.Context, id int64, confirm, user string) (string, error)
}
