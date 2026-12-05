// Package secretbox cifra segredos guardados no banco (AES-256-GCM), para
// que um dump sozinho não os revele.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// KeyBytes é o tamanho da chave (AES-256).
const KeyBytes = 32

// ErrOpen cobre texto cifrado adulterado, de outra chave ou de outro contexto.
var ErrOpen = errors.New("secretbox: não foi possível abrir o segredo")

// Box cifra e decifra com uma chave fixa.
type Box struct{ aead cipher.AEAD }

func New(key []byte) (Box, error) {
	if len(key) != KeyBytes {
		return Box{}, fmt.Errorf("secretbox: a chave precisa de %d bytes", KeyBytes)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return Box{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return Box{}, err
	}
	return Box{aead: aead}, nil
}

// Seal devolve nonce || texto cifrado. context amarra o segredo ao dono
// (ex.: o id do usuário): copiado para outra linha, não abre.
func (b Box) Seal(plain, context []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secretbox: gerando nonce: %w", err)
	}
	return b.aead.Seal(nonce, nonce, plain, context), nil
}

func (b Box) Open(sealed, context []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, ErrOpen
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], context)
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}
