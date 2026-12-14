// Package push rings a client's iPhone through the inaba push relay: a call push
// sealed to the client's key, signed with the companion's key. The relay's wire
// format is copied from inaba (internal/push/relay.go and internal/pushrelay/relay.go
// there), whose packages cannot be imported.
package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// KeySize is a seal key's length: AES-256.
const KeySize = 32

const (
	sealVersion = 0x01
	sealAD      = "scr01tray call push v1"
	nonceSize   = 12
)

var (
	ErrKey    = errors.New("push: the seal key is not 32 bytes")
	ErrSealed = errors.New("push: not a sealed push this client can open")
)

// NewKey makes a seal key: 32 random bytes.
func NewKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, nil
}

func aead(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, ErrKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal is 0x01 | nonce (12) | AES-256-GCM(plain), with "scr01tray call push v1" as
// the additional data.
func Seal(key, plain []byte) ([]byte, error) {
	gcm, err := aead(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 1+nonceSize, 1+nonceSize+len(plain)+gcm.Overhead())
	out[0] = sealVersion
	if _, err := rand.Read(out[1:]); err != nil {
		return nil, err
	}
	return gcm.Seal(out, out[1:], plain, []byte(sealAD)), nil
}

// Open reverses Seal.
func Open(key, sealed []byte) ([]byte, error) {
	gcm, err := aead(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < 1+nonceSize+gcm.Overhead() || sealed[0] != sealVersion {
		return nil, ErrSealed
	}
	plain, err := gcm.Open(nil, sealed[1:1+nonceSize], sealed[1+nonceSize:], []byte(sealAD))
	if err != nil {
		return nil, ErrSealed
	}
	return plain, nil
}
