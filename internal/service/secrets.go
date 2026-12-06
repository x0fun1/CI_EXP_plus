package service

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const keyPrefix = "enc:v1:"

func (w *Workspace) storeKey(key string) (string, error) {
	if key == "" {
		return "", nil
	}
	data, err := w.protect([]byte(key), true)
	if err != nil {
		return "", fmt.Errorf("无法加密 API Key: %w", err)
	}
	return keyPrefix + base64.StdEncoding.EncodeToString(data), nil
}

func (w *Workspace) readKey(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	value, ok := strings.CutPrefix(stored, keyPrefix)
	if !ok {
		return "", errors.New("无法读取 API Key，请重新填写并保存")
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err == nil && len(data) > 0 {
		plain, err := w.protect(data, false)
		if err == nil {
			return string(plain), nil
		}
	}
	return "", errors.New("当前设备无法解密 API Key，请重新填写并保存")
}
