package importer

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
)

func TestOverrideAprovadoCriaODeviceSemRegra(t *testing.T) {
	view, nb := scenario()
	ov := map[string]Override{"DEV-99": {Site: "pop-norte", Role: "sw", By: "chefe"}}
	res := BuildWith(view, nb, testRules(t), Options{Overrides: ov})

	assert.False(t, hasUnresolved(res, UnresolvedNoSite, "DEV-99"))
	dev := changesOf(res, model.KindDevice, "DEV-99")
	require.NotEmpty(t, dev)
	assert.Equal(t, "pop-norte", dev[model.FieldSite].To)
	assert.Equal(t, "sw", dev[model.FieldRole].To)
	assert.True(t, slices.ContainsFunc(res.Rows, func(r Row) bool {
		return r.Object == "DEV-99" && r.Field == model.FieldSite && r.Reason == "aprovação de chefe"
	}), "a regra registra quem aprovou (R9)")
}

func TestOverrideComSiteInexistenteContinuaPendente(t *testing.T) {
	view, nb := scenario()
	res := BuildWith(view, nb, testRules(t), Options{Overrides: map[string]Override{"DEV-99": {Site: "pop-fantasma", By: "chefe"}}})
	assert.True(t, hasUnresolved(res, UnresolvedUnknownSite, "DEV-99"))
	assert.Empty(t, changesOf(res, model.KindDevice, "DEV-99"))
}

func TestOverrideSoComRoleUsaARegraDeSite(t *testing.T) {
	view, nb := scenario()
	// RB-CENTRO-01 tem regra de site e de role; o override troca só a role.
	res := BuildWith(view, nb, testRules(t), Options{Overrides: map[string]Override{"RB-CENTRO-01": {Role: "olt", By: "chefe"}}})
	dev := changesOf(res, model.KindDevice, "RB-CENTRO-01")
	assert.Equal(t, "pop-centro", dev[model.FieldSite].To)
	assert.Equal(t, "olt", dev[model.FieldRole].To)
}

func TestR5_OverrideSoValeNaCriacao(t *testing.T) {
	view, nb := scenario()
	// dev-06 já existe no NetBox (SW-NORTE-01): site e role não mudam.
	ov := map[string]Override{"DEV-06": {Site: "pop-centro", Role: "olt", By: "chefe"}, "SW-NORTE-01": {Site: "pop-centro", Role: "olt", By: "chefe"}}
	res := BuildWith(view, nb, testRules(t), Options{Overrides: ov})
	dev := changesOf(res, model.KindDevice, "SW-NORTE-01")
	assert.NotContains(t, dev, model.FieldSite)
	assert.NotContains(t, dev, model.FieldRole)
	assert.Equal(t, Build(view, nb, testRules(t)).Plan.Changes, res.Plan.Changes, "override de device existente não muda o plano")
}
