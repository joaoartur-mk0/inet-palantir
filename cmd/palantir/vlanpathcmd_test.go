package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

func TestVLANPathSaidaEstavel(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, first, errOut := runArgs(t, "vlanpath", "--config", cfg, "--secrets", sec)
	require.Equal(t, 0, code, errOut)
	_, second, _ := runArgs(t, "vlanpath", "--config", cfg, "--secrets", sec)
	assert.Equal(t, first, second, "duas leituras iguais, mesma saída (R3)")
	assert.Contains(t, first, "VLAN ")
}

func TestVLANPathJSONFiltrado(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	code, out, errOut := runArgs(t, "vlanpath", "--config", cfg, "--secrets", sec, "--format", "json")
	require.Equal(t, 0, code, errOut)
	var all []vlanpath.Path
	require.NoError(t, json.Unmarshal([]byte(out), &all))
	require.NotEmpty(t, all)

	v := all[0].VLAN
	code, out, errOut = runArgs(t, "vlanpath", "--config", cfg, "--secrets", sec, "--format", "json", "--vlan", fmtVID(v))
	require.Equal(t, 0, code, errOut)
	var one []vlanpath.Path
	require.NoError(t, json.Unmarshal([]byte(out), &one))
	require.Len(t, one, 1)
	assert.Equal(t, v, one[0].VLAN)
}

func TestVLANPathFlagsInvalidas(t *testing.T) {
	cfg, sec := ambienteCollect(t)
	for _, args := range [][]string{{"--vlan", "4095"}, {"--vlan", "abc"}, {"--format", "xml"}, {"--timeout", "0s"}} {
		code, _, _ := runArgs(t, append([]string{"vlanpath", "--config", cfg, "--secrets", sec}, args...)...)
		assert.Equal(t, 2, code, "%v", args)
	}
}

func fmtVID(v uint16) string {
	b, _ := json.Marshal(v)
	return string(b)
}
