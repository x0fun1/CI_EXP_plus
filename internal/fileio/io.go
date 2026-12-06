package fileio

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Reader checks cancellation before every read. OnRead can sample transfer progress.
type Reader struct {
	Context context.Context
	Source  io.Reader
	OnRead  func(int)
}

func (r Reader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	n, err := r.Source.Read(p)
	if r.OnRead != nil && n != 0 {
		r.OnRead(n)
	}
	return n, err
}

// WriteAtomic publishes a synced copy from a temporary file on the same volume.
func WriteAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ci-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
