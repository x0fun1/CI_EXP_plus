package service

import (
	"math"
	"time"

	"ci-trainer/internal/model"
)

const libraryUsageTTL = 5 * time.Second

// The size includes untracked files, so SQLite alone cannot supply it. Known
// filesystem writes adjust the snapshot without delaying the next truth scan.
// Access is serialized with those writes by Workspace.files.
type libraryUsage struct {
	info      model.StorageInfo
	expiresAt time.Time
}

func (u *libraryUsage) store(info model.StorageInfo) {
	u.info = info
	u.expiresAt = time.Now().Add(libraryUsageTTL)
}

func (u *libraryUsage) invalidate() { u.expiresAt = time.Time{} }

func (u *libraryUsage) adjust(dir string, delta int64) {
	if u.expiresAt.IsZero() || u.info.LibraryDir != dir {
		return
	}
	n := u.info.LibraryBytes
	if delta < -n || delta > math.MaxInt64-n {
		u.invalidate()
		return
	}
	u.info.LibraryBytes += delta
}
