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
// IP e platform; com Monitorar, a credencial SNMP do device (R7).
type DeviceInput struct {
	IP, Name, Platform, Model, Site, Role, Description string
	// Monitored: levar ao LibreNMS e ao Netdisco (tag monitorar, M4.11).
	Monitored bool
	// Creds são as credenciais do próprio device (ADR 0010). Bloco nil sai
	// do device; segredo em branco mantém o guardado. Nunca voltam à
	// página: Stored, na linha, só tem usuário e versão.
	Creds Credentials
}

// Credentials são os blocos de credencial do formulário do device.
type Credentials struct {
	SNMP, SSH, Telnet, RouterOS *BlockInput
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
	Origin string
	// Stored são as credenciais guardadas do device, sem os segredos.
	Stored                          StoredCreds
	CreatedBy, UpdatedBy, RetiredBy string
	UpdatedAt                       pgtype.Timestamptz
}

// DeviceChoices são as opções do formulário.
type DeviceChoices struct {
	Sites, Roles []Choice
	Platforms    []string
}

// DeviceManager cria, edita e retira os devices do portal, no modo
// modes.approve_pending (R2). Cada ação devolve a mensagem para o operador;
// um *DecisionError diz por que ela não se aplica.
type DeviceManager interface {
	List(ctx context.Context) ([]DeviceRow, error)
	Get(ctx context.Context, id int64) (DeviceRow, error)
	Choices(ctx context.Context) (DeviceChoices, error)
	Create(ctx context.Context, in DeviceInput, user string) (string, error)
	// Update muda o cadastro e as credenciais. Num device já criado, os
	// campos do portal vão ao NetBox na hora (ADR 0010, R5).
	Update(ctx context.Context, id int64, in DeviceInput, user string) (string, error)
	// Retire passa o device para decommissioning (nunca apaga, R4) e tira
	// o cadastro da fonte portal.
	Retire(ctx context.Context, id int64, user string) (string, error)
	// Delete exclui o device do cadastro, do NetBox, do LibreNMS e do
	// Netdisco (R4, ADR 0010). confirm é o nome do device digitado pelo
	// operador; sem ele igual, nada é feito.
	Delete(ctx context.Context, id int64, confirm, user string) (string, error)
}
