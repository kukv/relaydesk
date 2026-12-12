// Package secretbox は秘密を AES-256-GCM で封じる。封の形式は nonce(12 バイト) || 暗号文。
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

const keySize = 32

// Box は 1 本の鍵で封じる・開ける。エラーの文に鍵と平文は入れない。
type Box struct {
	aead cipher.AEAD
}

// New は 32 バイトの鍵から Box を作る。
func New(key []byte) (*Box, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("secretbox: 鍵は %d バイトで指定する(%d バイト)", keySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("secretbox: 暗号を初期化できない")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("secretbox: 暗号を初期化できない")
	}
	return &Box{aead: aead}, nil
}

// Seal は plain を封じる。aad は開けるときにも同じ値が要る(別の行に写した封を開けないため)。
func (b *Box) Seal(plain, aad []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("secretbox: nonce を作れない")
	}
	return b.aead.Seal(nonce, nonce, plain, aad), nil
}

// Open は Seal の出力を開く。改ざん・別の aad・短すぎる入力はエラー。
func (b *Box) Open(sealed, aad []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead() {
		return nil, errors.New("secretbox: 封が短すぎる")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil {
		return nil, errors.New("secretbox: 封を開けない")
	}
	return plain, nil
}
