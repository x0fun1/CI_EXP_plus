//go:build !windows && !linux && !darwin

package service

import (
	"errors"
	"os"
)

func moveStorageFileNoReplace(root *os.Root, oldName, newName string) error {
	if err := root.Link(oldName, newName); err != nil {
		return err
	}
	if err := root.Remove(oldName); err != nil {
		return errors.Join(err, root.Remove(newName))
	}
	return nil
}
