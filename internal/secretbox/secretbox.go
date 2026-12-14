// Package secretbox cifra os segredos que o Palantir guarda no banco
// (ADR 0009, R10): AES-256-GCM da biblioteca padrão, nonce aleatório por
// gravação e o nome do segredo como dado autenticado, para que um valor
// copiado de uma linha para outra não seja aceito. A chave mestra fica num
// arquivo 0600 fora do banco.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// KeySize é o tamanho da chave mestra (AES-256).
const KeySize = 32

// aadPrefix separa o dado autenticado do Palantir de qualquer outro uso da
// mesma chave.
const aadPrefix = "inet-palantir/secret:"

// ErrOpen é a falha ao abrir um valor: chave errada, valor adulterado ou
// copiado de outra linha. Nunca carrega o conteúdo.
var ErrOpen = errors.New("segredo não pôde ser aberto (chave mestra errada ou valor adulterado)")

// Key é a chave mestra carregada. O valor nunca sai do pacote.
type Key struct {
	id   string
	aead cipher.AEAD
}

// ID identifica a chave sem revelá-la: os 16 primeiros dígitos hex do
// SHA-256 da chave. Gravado junto de cada valor cifrado.
func (k *Key) ID() string { return k.id }

// String nunca mostra a chave.
func (k *Key) String() string { return "chave-mestra(" + k.id + ")" }

// New cria a chave a partir dos 32 bytes.
func New(raw []byte) (*Key, error) {
	if len(raw) != KeySize {
		return nil, fmt.Errorf("chave mestra com %d bytes; são %d", len(raw), KeySize)
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, fmt.Errorf("chave mestra: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("chave mestra: %w", err)
	}
	sum := sha256.Sum256(raw)
	return &Key{id: hex.EncodeToString(sum[:])[:16], aead: aead}, nil
}

// Generate devolve uma chave nova, em hexadecimal, para gravar no arquivo.
func Generate() (string, error) {
	raw := make([]byte, KeySize)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("gerar chave mestra: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// LoadFile lê a chave mestra: 64 dígitos hexadecimais, num arquivo com
// permissão 0600 ou mais restrita. A mensagem de erro nunca cita o
// conteúdo.
func LoadFile(path string) (*Key, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("chave mestra: %w", err)
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("chave mestra %s: permissão %04o é aberta demais; use 0600", path, perm)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- caminho informado pelo operador, permissão conferida acima
	if err != nil {
		return nil, fmt.Errorf("chave mestra: %w", err)
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(raw) != KeySize {
		return nil, fmt.Errorf("chave mestra %s: conteúdo inválido (esperados %d dígitos hexadecimais)", path, 2*KeySize)
	}
	return New(raw)
}

// WriteFile grava uma chave nova em path com permissão 0600. Nunca
// sobrescreve: se o arquivo existe, é erro.
func WriteFile(path, hexKey string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- caminho informado pelo operador
	if err != nil {
		return fmt.Errorf("gravar chave mestra: %w", err)
	}
	if _, err := f.WriteString(hexKey + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("gravar chave mestra: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("gravar chave mestra: %w", err)
	}
	return f.Close()
}

func aad(name string) []byte { return []byte(aadPrefix + name) }

// Seal cifra plaintext do segredo name. Devolve o nonce (aleatório, 96
// bits) e o texto cifrado.
func (k *Key) Seal(name string, plaintext []byte) (nonce, ciphertext []byte, err error) {
	nonce = make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("nonce: %w", err)
	}
	return nonce, k.aead.Seal(nil, nonce, plaintext, aad(name)), nil
}

// Open decifra o segredo name. Falha (ErrOpen) se a chave, o nome ou o
// conteúdo não baterem.
func (k *Key) Open(name string, nonce, ciphertext []byte) ([]byte, error) {
	if len(nonce) != k.aead.NonceSize() {
		return nil, ErrOpen
	}
	out, err := k.aead.Open(nil, nonce, ciphertext, aad(name))
	if err != nil {
		return nil, ErrOpen
	}
	return out, nil
}
