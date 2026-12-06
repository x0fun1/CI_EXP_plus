package service

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMaterialTrashExpiryRetainsYoungerItems(t *testing.T) {
	root := t.TempDir()
	w := testWorkspace(t, filepath.Join(root, "data"))
	lib := NewMaterialService(w)
	now := time.Date(2026, 11, 25, 12, 14, 0, 502000000, time.UTC)
	cutoff := now.Add(-7 * 24 * time.Hour)
	justExpired := cutoff.Add(-time.Nanosecond)
	stillRecent := cutoff.Add(100 * time.Microsecond)
	content := []byte("managed contents")

	makeFolder := func(name string, deleted bool, at any) string {
		t.Helper()
		folder, err := lib.CreateFolder(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.db.Exec(`UPDATE material_folders SET is_deleted=?,deleted_at=? WHERE id=?`, deleted, at, folder.ID); err != nil {
			t.Fatal(err)
		}
		return folder.ID
	}
	expiredFolder := makeFolder("archive", true, justExpired)
	boundaryFolder := makeFolder("boundary", true, cutoff.Format(time.RFC3339Nano))
	youngerFolder := makeFolder("recent folder", true, stillRecent)
	activeFolder := makeFolder("library", false, justExpired)

	directory := w.paths.LibraryDir()
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	insert := func(path, folderID string, deleted bool, deletedAt any, grouped bool) string {
		t.Helper()
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		stored, external := "", path
		if relative, ok := pathWithin(directory, path); ok {
			stored, external = filepath.ToSlash(relative), ""
		}
		if _, err := w.db.Exec(`INSERT INTO materials
			(id,name,stored_path,legacy_external_path,media_type,duration_ms,size_bytes,folder_id,is_deleted,deleted_at,deleted_with_folder)
			VALUES (?,?,?,?,'audio',100,?,?,?,?,?)`, id, filepath.Base(path), stored, external, len(content), folderID, deleted, deletedAt, grouped); err != nil {
			t.Fatal(err)
		}
		return id
	}
	oldPath := filepath.Join(directory, "old.wav")
	boundaryPath := filepath.Join(directory, "boundary.wav")
	youngPath := filepath.Join(directory, "young.wav")
	undatedPath := filepath.Join(directory, "undated.wav")
	activePath := filepath.Join(directory, "active.wav")
	externalPath := filepath.Join(root, "source.wav")
	untrackedPath := filepath.Join(directory, "untracked.wav")
	if err := os.WriteFile(untrackedPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	oldID := insert(oldPath, youngerFolder, true, justExpired, false)
	boundaryID := insert(boundaryPath, expiredFolder, true, cutoff.In(time.FixedZone("CST", 8*3600)).Format(time.RFC3339Nano), true)
	youngID := insert(youngPath, expiredFolder, true, stillRecent, true)
	undatedID := insert(undatedPath, "", true, nil, false)
	activeID := insert(activePath, activeFolder, false, justExpired, false)
	externalID := insert(externalPath, "", true, justExpired, false)

	if err := lib.autoCleanExpiredTrash(now); err != nil {
		t.Fatal(err)
	}
	assertMissing := func(table string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			var found string
			err := w.db.QueryRow(`SELECT id FROM `+table+` WHERE id=?`, id).Scan(&found)
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("expected %s to be removed from %s, got %v", id, table, err)
			}
		}
	}
	assertMissing("materials", oldID, boundaryID, externalID)
	assertMissing("material_folders", expiredFolder, boundaryFolder)
	materialFileMissing(t, oldPath)
	materialFileMissing(t, boundaryPath)
	for _, path := range []string{youngPath, undatedPath, activePath, externalPath, untrackedPath} {
		if !bytes.Equal(content, materialFileBytes(t, path)) {
			t.Fatalf("expiry changed file %s", path)
		}
	}
	trash, err := lib.ListTrash()
	if err != nil || len(trash.Folders) != 1 || trash.Folders[0].ID != youngerFolder || len(trash.Materials) != 2 ||
		trash.Materials[0].ID != youngID || trash.Materials[0].FolderID != "" || trash.Materials[0].DeletedAt == nil ||
		!trash.Materials[0].DeletedAt.Equal(stillRecent) || trash.Materials[1].ID != undatedID {
		t.Fatalf("unexpected surviving trash: %+v, %v", trash, err)
	}
	var grouped bool
	if err := w.db.QueryRow(`SELECT deleted_with_folder FROM materials WHERE id=?`, youngID).Scan(&grouped); err != nil || grouped {
		t.Fatalf("remaining material still marked as deleted with folder: %t, %v", grouped, err)
	}
	active, err := lib.ListMaterialsAndFolders(activeFolder)
	if err != nil || len(active.Materials) != 1 || active.Materials[0].ID != activeID {
		t.Fatalf("expiry affected active library contents: %+v, %v", active, err)
	}
}

func TestWorkspaceStartupCleansExpiredMaterialTrash(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(w.root, "settings.json"), []byte(`{"senseVoiceDirectory":""}`), 0600); err != nil {
		t.Fatal(err)
	}
	lib := NewMaterialService(w)
	folder, err := lib.CreateFolder("expired before startup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`UPDATE material_folders SET is_deleted=1,deleted_at=datetime('now','-8 days') WHERE id=?`, folder.ID); err != nil {
		t.Fatal(err)
	}
	//lint:ignore SA1012 No Wails frontend is attached to this startup fixture.
	w.Start(nil)
	trash, err := lib.ListTrash()
	if err != nil || len(trash.Folders) != 0 {
		t.Fatalf("startup did not clean expired trash: %+v, %v", trash, err)
	}
}

func TestTrashRecoveryPreservesUntrackedPrefixMatch(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	name := materialDelete + uuid.NewString()
	const marker = "untracked file created by the user"
	storageTestWrite(t, w.paths.LibraryDir(), name, marker)
	if err := NewMaterialService(w).AutoCleanExpiredTrash(); err != nil {
		t.Fatal(err)
	}
	storageTestRead(t, w.paths.LibraryDir(), name, marker)
}
