package importer

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCleanTiraNULETrocaUTF8Invalido(t *testing.T) {
	assert.Equal(t, "uplink", Clean("uplink\x00\x00"))
	assert.Equal(t, "porta \uFFFD", Clean("porta \xff"))
	assert.Equal(t, "ação", Clean("ação"), "UTF-8 válido não muda")
	assert.Equal(t, "'=1", cell("\x00=1"), "a limpeza vem antes do escape de fórmula")
}
