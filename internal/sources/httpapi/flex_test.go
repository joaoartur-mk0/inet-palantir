package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTiposFlexiveis(t *testing.T) {
	var v struct {
		A, B, C, D, E Int
		F, G, H, I    Bool
		J, K, L       Str
	}
	in := `{"A": 1, "B": "2", "C": null, "D": "", "E": 1.0,
	        "F": 1, "G": "0", "H": true, "I": null,
	        "J": "x", "K": 3, "L": null}`
	require.NoError(t, json.Unmarshal([]byte(in), &v))
	assert.Equal(t, []Int{1, 2, 0, 0, 1}, []Int{v.A, v.B, v.C, v.D, v.E})
	assert.Equal(t, []Bool{true, false, true, false}, []Bool{v.F, v.G, v.H, v.I})
	assert.Equal(t, []Str{"x", "3", ""}, []Str{v.J, v.K, v.L})
}

func TestTiposFlexiveisRecusamLixo(t *testing.T) {
	var i Int
	require.Error(t, json.Unmarshal([]byte(`"abc"`), &i))
	var b Bool
	require.Error(t, json.Unmarshal([]byte(`"talvez"`), &b))
	var s Str
	require.Error(t, json.Unmarshal([]byte(`{}`), &s))
}
