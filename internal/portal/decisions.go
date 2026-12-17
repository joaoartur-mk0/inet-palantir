package portal

import "context"

// Choice é uma opção de site ou role na aprovação.
type Choice struct{ Slug, Name string }

// Decider decide sobre pendências a pedido de um approver (M4.3). Cada
// método devolve a mensagem para o operador; um *DecisionError diz por que
// a decisão não se aplica (status HTTP e texto).
type Decider interface {
	// Choices lista os sites e as roles do NetBox.
	Choices(ctx context.Context) (sites, roles []Choice, err error)
	// Approve cria no NetBox o device novo de uma pendência sem site ou
	// sem role, com o site e a role escolhidos (modes.approve_pending). O
	// descoberto entra no cadastro com as credenciais da escolha.
	Approve(ctx context.Context, id int64, user string, a Approval) (string, error)
	// Exception marca uma pendência aberta como exceção aceita.
	Exception(ctx context.Context, id int64, user string) (string, error)
	// Reopen volta uma exceção para aberta.
	Reopen(ctx context.Context, id int64, user string) (string, error)
	// Retry põe de novo na fila o provisionamento que falhou.
	Retry(ctx context.Context, id int64, user string) (string, error)
}

// Approval é a escolha do approver ao aprovar uma pendência.
type Approval struct {
	Site, Role string
	// Creds são as credenciais do device descoberto (ADR 0010); os
	// segredos nunca voltam à página nem à API (R10).
	Creds Credentials
}

// DecisionError é uma decisão que não se aplica (pendência inexistente,
// já decidida, de outro tipo, escolha inválida).
type DecisionError struct {
	Status int
	Msg    string
}

func (e *DecisionError) Error() string { return e.Msg }
