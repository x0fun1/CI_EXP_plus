//go:build !windows

package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

func (w *Workspace) protect(data []byte, encrypt bool) ([]byte, error) {
	w.key.Lock()
	defer w.key.Unlock()
	path := filepath.Join(w.root, "credentials.key")
	key, err := os.ReadFile(path)
	if encrypt && errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err == nil {
			err = writeAtomic(path, key)
		}
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if encrypt {
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		return gcm.Seal(nonce, nonce, data, nil), nil
	}
	if len(data) < gcm.NonceSize() {
		return nil, errors.New("密文无效")
	}
	return gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
}
