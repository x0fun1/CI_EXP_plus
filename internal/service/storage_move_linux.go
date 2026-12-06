package service

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func moveStorageFileNoReplace(root *os.Root, oldName, newName string) error {
	parent, err := root.Open(filepath.Dir(oldName))
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.Fd())
	return unix.Renameat2(fd, filepath.Base(oldName), fd, filepath.Base(newName), unix.RENAME_NOREPLACE)
}
