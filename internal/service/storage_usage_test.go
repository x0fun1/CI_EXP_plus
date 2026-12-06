package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ci-trainer/internal/media"
)

func TestStorageUsageCacheTracksPhysicalBytes(t *testing.T) {
	if _, err := media.Tool("ffprobe"); err != nil {
		t.Skip(err)
	}
	w := testWorkspace(t, t.TempDir())
	storage, library := NewStorageService(w), NewMaterialService(w)
	root := w.paths.LibraryDir()
	storageTestWrite(t, root, "untracked.txt", "123456")
	check := func(want int64) {
		t.Helper()
		got, err := storage.GetStorageInfo()
		if err != nil || got.LibraryBytes != want {
			t.Fatalf("library size = %d, want %d, err = %v", got.LibraryBytes, want, err)
		}
	}
	setExpiry := func(at time.Time) {
		w.files.Lock()
		w.libraryUsage.expiresAt = at
		w.files.Unlock()
	}
	check(6)
	setExpiry(time.Now().Add(time.Hour)) // Make the test independent of native probe latency.
	storageTestWrite(t, root, filepath.Join("nested", "outside edit.txt"), "789")
	check(6)
	source := filepath.Join(t.TempDir(), "source.wav")
	writeReviewFixture(t, source, []reviewInput{{samples: 16000, value: 1000}})
	item, err := library.ImportMaterial(source, "")
	if err != nil {
		t.Fatal(err)
	}
	check(6 + item.SizeBytes)
	if err := library.SoftDeleteMaterial(item.ID); err != nil {
		t.Fatal(err)
	}
	check(6 + item.SizeBytes) // Retention does not change physical size.
	if err := library.PermanentDeleteMaterial(item.ID); err != nil {
		t.Fatal(err)
	}
	check(6)
	setExpiry(time.Now().Add(-time.Second))
	check(9)
	setExpiry(time.Now().Add(time.Hour))
	storageTestWrite(t, root, "another edit.txt", "0")
	bad := filepath.Join(t.TempDir(), "broken.wav")
	writeRestartFixture(t, bad, "not an audio file")
	if _, err := library.ImportMaterial(bad, ""); err == nil {
		t.Fatal("expected import to fail")
	}
	check(10) // Uncertain mutations set the cache dirty.
	target := t.TempDir()
	storageTestWrite(t, target, "existing.txt", "12")
	if got, err := storage.ChangeLibraryPath(target); err != nil || got.LibraryBytes != 12 || got.CleanupWarning != "" {
		t.Fatalf("move did not refresh the size: %+v, %v", got, err)
	}
	check(12)
}

func TestMaterialCatalogUsesIndexAndConfinesListingPaths(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	root := w.paths.LibraryDir()
	nested := filepath.Join("nested", "file.wav")
	storageTestWrite(t, root, nested, "owned file")
	external := filepath.Join(w.root, "external.wav")
	writeRestartFixture(t, external, "external file")
	add := func(index int, name, stored, legacy string) {
		t.Helper()
		if _, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,legacy_external_path,media_type,folder_id,is_deleted)
			VALUES (?,?,?,?,'audio',NULL,NULL)`, storagePropertyID(1, index), name, stored, legacy); err != nil {
			t.Fatal(err)
		}
	}
	add(1, "nested", filepath.ToSlash(nested), "")
	add(2, "escape", "../external.wav", "")
	add(3, "legacy", "", external)
	service := NewMaterialService(w)
	read := func() map[string]string {
		t.Helper()
		page, err := service.ListMaterialsAndFolders("")
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[string]string)
		for _, item := range page.Materials {
			out[item.Name] = item.MediaPath
		}
		return out
	}
	if paths := read(); len(paths) != 3 || paths["nested"] != filepath.Join(root, nested) || paths["escape"] != "" || paths["legacy"] != external {
		t.Fatalf("unexpected catalog paths for nullable legacy rows: %v", paths)
	}
	rows, err := w.db.Query(`EXPLAIN QUERY PLAN `+materialSelect+activeMaterialPage, "")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(steps, "; ")
	t.Log(plan)
	if !strings.Contains(plan, "SEARCH m USING INDEX idx_materials_active_catalog") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("catalog query should seek and order through its index: %s", plan)
	}
	t.Run("filesystem links", func(t *testing.T) {
		if err := os.Symlink(external, filepath.Join(root, "escape.wav")); err != nil {
			t.Skipf("cannot create symbolic links: %v", err)
		}
		add(4, "symlink escape", "escape.wav", "")
		if got := read(); len(got) != 4 || got["symlink escape"] != "" {
			t.Fatalf("catalog exposed a symlink escape: %v", got)
		}
	})
}
