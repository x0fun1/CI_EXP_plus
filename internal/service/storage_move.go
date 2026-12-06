package service

import (
	"ci-trainer/internal/fileio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const libraryMoveReceiptName = ".library-move.json"

// A receipt authorizes retrying this pair only. It grants no permission to
// remove a destination file: a published file can be reused only after its
// bytes are verified against the current source. The ID reserves temporary
// names so a process interruption cannot leave a partial file at a final name.
type libraryMoveReceipt struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

func loadLibraryMoveReceipt(path string) (libraryMoveReceipt, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return libraryMoveReceipt{}, nil
	}
	if err != nil {
		return libraryMoveReceipt{}, err
	}
	var receipt libraryMoveReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return libraryMoveReceipt{}, err
	}
	if !validID(receipt.ID) || !filepath.IsAbs(receipt.Source) || !filepath.IsAbs(receipt.Destination) {
		return libraryMoveReceipt{}, errors.New("迁移记录无效")
	}
	return receipt, nil
}

func saveLibraryMoveReceipt(path string, receipt libraryMoveReceipt) error {
	if receipt.ID == "" {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return fileio.WriteAtomic(path, data)
}

func planLibraryMove(path, source, destination string) (next, previous libraryMoveReceipt, resume bool, err error) {
	previous, err = loadLibraryMoveReceipt(path)
	if err != nil {
		return next, previous, false, fmt.Errorf("读取上次素材库迁移记录: %w", err)
	}
	if previous.ID != "" && sameStorageDirectory(previous.Source, source) && sameStorageDirectory(previous.Destination, destination) {
		return previous, previous, true, nil
	}
	// If configuration committed before cleanup, going back can reuse the
	// unchanged source copies. It gets a fresh ID for the other direction.
	resume = previous.ID != "" && sameStorageDirectory(previous.Destination, source) && sameStorageDirectory(previous.Source, destination)
	next = libraryMoveReceipt{ID: uuid.NewString(), Source: source, Destination: destination}
	if err := saveLibraryMoveReceipt(path, next); err != nil {
		return next, previous, resume, fmt.Errorf("记录素材库迁移: %w", err)
	}
	return next, previous, resume, nil
}
