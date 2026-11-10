package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFuncCheckerRepassaNomeEErro(t *testing.T) {
	falha := errors.New("netdisco: GET /api/v1/statistics: HTTP 401")
	c := FuncChecker{CheckName: "netdisco", Fn: func(context.Context) error { return falha }}
	assert.Equal(t, "netdisco", c.Name())
	assert.ErrorIs(t, c.Check(t.Context()), falha)
}
