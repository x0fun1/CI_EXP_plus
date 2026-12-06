package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

func TestMaterialLibraryLifecycle(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := media.Tool(name); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	w := testWorkspace(t, filepath.Join(root, "data"))
	lib := NewMaterialService(w)
	source := filepath.Join(root, "示例原声.WAV")
	if _, err := media.Run(w.ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i",
		"sine=frequency=500:sample_rate=16000:duration=0.2", "-c:a", "pcm_s16le", source); err != nil {
		t.Fatal(err)
	}
	folder, err := lib.CreateFolder(" 目录 ")
	if err != nil || folder.Name != "目录" {
		t.Fatalf("create: %+v, %v", folder, err)
	}
	if renamed, err := lib.RenameFolder(folder.ID, "目录改名"); err != nil || renamed.Name != "目录改名" {
		t.Fatalf("rename: %+v, %v", renamed, err)
	}
	add := func(folderID string) model.Material {
		t.Helper()
		item, err := lib.ImportMaterial(source, folderID)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(item.MediaPath) != w.paths.LibraryDir() || filepath.Ext(item.MediaPath) != ".wav" ||
			item.Name != "示例原声.WAV" || item.DurationMs != 200 || item.FolderID != folderID {
			t.Fatalf("bad import result: %+v", item)
		}
		return item
	}
	moved := add("")
	grouped := add(folder.ID)
	independent := add(folder.ID)
	solo := add("")
	original, err := os.ReadFile(source)
	if err != nil || int64(len(original)) != moved.SizeBytes {
		t.Fatalf("original: %d, %v", len(original), err)
	}
	if !bytes.Equal(original, materialFileBytes(t, moved.MediaPath)) {
		t.Fatal("import changed the audio file")
	}
	if err := lib.MoveMaterialToFolder(moved.ID, folder.ID); err != nil {
		t.Fatal(err)
	}
	listing, err := lib.ListMaterialsAndFolders("")
	if err != nil || len(listing.Folders) != 1 || listing.Folders[0].MaterialCount != 3 ||
		listing.Folders[0].SizeBytes != 3*moved.SizeBytes || len(listing.Materials) != 1 || listing.Materials[0].ID != solo.ID {
		t.Fatalf("root after move: %+v, %v", listing, err)
	}
	if err := lib.MoveMaterialToFolder(solo.ID, folder.ID); err != nil {
		t.Fatal(err)
	}
	if err := lib.MoveMaterialToFolder(solo.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := lib.SoftDeleteMaterial(independent.ID); err != nil {
		t.Fatal(err)
	}
	if err := lib.SoftDeleteFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := materialForPractice(w.ctx, w.db, grouped.ID); err == nil {
		t.Fatal("a trashed material was available to start a practice")
	}
	trash, err := lib.ListTrash()
	if err != nil || len(trash.Folders) != 1 || trash.Folders[0].DeletedAt == nil || len(trash.Materials) != 3 {
		t.Fatalf("trash after folder deletion: %+v, %v", trash, err)
	}
	for _, item := range trash.Materials {
		if item.DeletedAt == nil || !bytes.Equal(original, materialFileBytes(t, item.MediaPath)) {
			t.Fatalf("soft deletion touched the file: %+v", item)
		}
	}
	if err := lib.RestoreMaterial(moved.ID); err != nil {
		t.Fatal(err)
	}
	if m, err := materialForPractice(w.ctx, w.db, moved.ID); err != nil || m.FolderID != "" || m.DeletedAt != nil {
		t.Fatalf("restore from a deleted folder: %+v, %v", m, err)
	}
	if err := lib.RestoreFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	listing, err = lib.ListMaterialsAndFolders(folder.ID)
	if err != nil || len(listing.Materials) != 1 || listing.Materials[0].ID != grouped.ID || listing.TrashCount != 1 {
		t.Fatalf("restore folder revived a previously trashed file: %+v, %v", listing, err)
	}
	if err := lib.PermanentDeleteFolder(folder.ID); err == nil {
		t.Fatal("permanent deletion accepted an active folder")
	}
	if err := lib.SoftDeleteFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	if err := lib.PermanentDeleteFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	materialFileMissing(t, grouped.MediaPath)
	materialFileMissing(t, independent.MediaPath)
	if err := lib.SoftDeleteMaterial(solo.ID); err != nil {
		t.Fatal(err)
	}
	if err := lib.PermanentDeleteMaterial(solo.ID); err != nil {
		t.Fatal(err)
	}
	materialFileMissing(t, solo.MediaPath)
	if err := lib.SoftDeleteAllMaterials(); err != nil {
		t.Fatal(err)
	}
	materialFileBytes(t, moved.MediaPath)
	active := add("")
	if err := lib.EmptyTrash(); err != nil {
		t.Fatal(err)
	}
	if trash, err := lib.ListTrash(); err != nil || len(trash.Materials)+len(trash.Folders) != 0 {
		t.Fatalf("trash after purge: %+v, %v", trash, err)
	}
	materialFileMissing(t, moved.MediaPath)
	if !bytes.Equal(original, materialFileBytes(t, source)) || !bytes.Equal(original, materialFileBytes(t, active.MediaPath)) {
		t.Fatal("purge touched the original or an active material")
	}
}

func TestMaterialPurgeRecoversStagedFilesAndPreservesExternalReferences(t *testing.T) {
	root := t.TempDir()
	w := testWorkspace(t, filepath.Join(root, "data"))
	lib := NewMaterialService(w)
	files, err := lib.openMaterialRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	id := uuid.NewString()
	name := id + ".wav"
	path := filepath.Join(files.Name(), name)
	content := []byte("sample file")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	save := func(id, storedPath, externalPath string) {
		t.Helper()
		_, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,legacy_external_path,media_type,duration_ms,size_bytes,is_deleted)
			VALUES (?,'sample',?,?,'audio',100,11,1)`, id, storedPath, externalPath)
		if err != nil {
			t.Fatal(err)
		}
	}
	save(id, name, "")
	staged := materialDelete + id
	if err := files.Rename(name, staged); err != nil {
		t.Fatal(err)
	}
	if err := lib.AutoCleanExpiredTrash(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, materialFileBytes(t, path)) {
		t.Fatal("recovery failed to restore rolled back contents")
	}
	if err := files.Rename(name, staged); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`DELETE FROM materials WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err := lib.AutoCleanExpiredTrash(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, materialFileBytes(t, filepath.Join(files.Name(), staged))) {
		t.Fatal("recovery changed an unproven staged file")
	}
	outside := filepath.Join(root, "legacy.wav")
	if err := os.WriteFile(outside, content, 0600); err != nil {
		t.Fatal(err)
	}
	legacyID := uuid.NewString()
	save(legacyID, "", outside)
	if err := lib.PermanentDeleteMaterial(legacyID); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, materialFileBytes(t, outside)) {
		t.Fatal("purge modified an external file")
	}
	if err := files.Mkdir("library copy", 0700); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(files.Name(), "library copy", "sample.wav")
	if err := os.WriteFile(nested, content, 0600); err != nil {
		t.Fatal(err)
	}
	nestedID := uuid.NewString()
	save(nestedID, "library copy/sample.wav", "")
	if err := lib.PermanentDeleteMaterial(nestedID); err != nil {
		t.Fatal(err)
	}
	materialFileMissing(t, nested)
}

func materialFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func materialFileMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected to delete %s, got %v", path, err)
	}
}
