package service

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func moveStorageFileNoReplace(root *os.Root, oldName, newName string) error {
	oldPath, err := storageMovePath(filepath.Join(root.Name(), oldName))
	if err != nil {
		return err
	}
	newPath, err := storageMovePath(filepath.Join(root.Name(), newName))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(oldPath, newPath, windows.MOVEFILE_WRITE_THROUGH)
}

func storageMovePath(path string) (*uint16, error) {
	if !strings.HasPrefix(path, `\\?\`) {
		if strings.HasPrefix(path, `\\`) {
			path = `\\?\UNC\` + path[2:]
		} else {
			path = `\\?\` + path
		}
	}
	return windows.UTF16PtrFromString(path)
}
