package service

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// These benchmarks use isolated on-disk workspaces. Timings include the public
// service operation, but exclude fixture creation and workspace shutdown.
func BenchmarkAuditGetStorageInfo(b *testing.B) {
	benchmarkAuditGetStorageInfo(b, false)
}

// The unchanged baseline above measures repeated reads and includes its first
// cold call. This variant measures the metadata walk on every operation.
func BenchmarkAuditGetStorageInfoCold(b *testing.B) {
	benchmarkAuditGetStorageInfo(b, true)
}

func benchmarkAuditGetStorageInfo(b *testing.B, cold bool) {
	const fileSize = 256
	for _, files := range []int{0, 1000, 10000} {
		b.Run(fmt.Sprintf("files_%d", files), func(b *testing.B) {
			data := b.TempDir()
			auditStorageFiles(b, filepath.Join(data, materialDirectory), files, fileSize, 0)
			w := auditStorageWorkspace(b, data)
			service := NewStorageService(w)
			wantBytes := int64(files * fileSize)
			b.ReportAllocs()
			for b.Loop() {
				if cold {
					w.libraryUsage.invalidate() // Only this benchmark goroutine uses the workspace.
				}
				info, err := service.GetStorageInfo()
				if err != nil || info.LibraryBytes != wantBytes {
					b.Fatalf("GetStorageInfo: bytes=%d, want %d, err=%v", info.LibraryBytes, wantBytes, err)
				}
			}
		})
	}
}

// One operation moves a complete library on the same volume, including copying,
// verification, persisting the path, and cleaning up the departed directory.
// MB/s reports logical payload bytes, independent of the number of I/O passes.
func BenchmarkAuditLibraryMigration(b *testing.B) {
	for _, fixture := range []struct {
		name                      string
		files, bytes, filesPerDir int
	}{
		{"many_256x64KiB", 256, 64 << 10, 32},
		{"large_1x32MiB", 1, 32 << 20, 0},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			data, other := b.TempDir(), b.TempDir()
			original := filepath.Join(data, materialDirectory)
			auditStorageFiles(b, original, fixture.files, fixture.bytes, fixture.filesPerDir)
			service := NewStorageService(auditStorageWorkspace(b, data))
			payload := int64(fixture.files * fixture.bytes)
			b.SetBytes(payload)
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				target := other
				if i%2 == 1 {
					target = original
				}
				info, err := service.ChangeLibraryPath(target)
				if err != nil || info.LibraryBytes != payload || info.CleanupWarning != "" {
					b.Fatalf("ChangeLibraryPath: bytes=%d, want %d, cleanup=%q, err=%v", info.LibraryBytes, payload, info.CleanupWarning, err)
				}
			}
		})
	}
}

// Listing fixtures include a real file per row, so the benchmarks also measure
// the path validation performed before returning material metadata.
func BenchmarkAuditMaterialListing(b *testing.B) {
	const folders, itemsPerFolder, rootItems, trashItems = 32, 64, 128, 128
	w := auditStorageWorkspace(b, b.TempDir())
	ctx := b.Context()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO materials
		(id,name,stored_path,media_type,duration_ms,size_bytes,folder_id,is_deleted,deleted_at)
		VALUES (?,?,?,'audio',1000,1,?,?,?)`)
	if err != nil {
		b.Fatal(err)
	}
	defer insert.Close()
	folderID := func(i int) string { return fmt.Sprintf("f8510fa0-70ec-466b-bfd1-%012x", i) }
	for i := range folders {
		if _, err := tx.ExecContext(ctx, `INSERT INTO material_folders (id,name) VALUES (?,?)`, folderID(i), fmt.Sprintf("Folder %02d", i)); err != nil {
			b.Fatal(err)
		}
	}
	root := w.paths.LibraryDir()
	const inFolders = folders * itemsPerFolder
	deletedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range inFolders + rootItems + trashItems {
		id := fmt.Sprintf("88ac1efb-f14d-43d2-a80d-%012x", i)
		name := id + ".wav"
		folder := ""
		deleted := i >= inFolders+rootItems
		var at any
		if i < inFolders {
			folder = folderID(i / itemsPerFolder)
		} else if deleted {
			at = deletedAt
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte{0x47}, 0600); err != nil {
			b.Fatal(err)
		}
		if _, err := insert.ExecContext(ctx, id, name, name, folder, deleted, at); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	service := NewMaterialService(w)
	b.Run("root", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := service.ListMaterialsAndFolders("")
			if err != nil || len(out.Folders) != folders || len(out.Materials) != rootItems || out.TrashCount != trashItems {
				b.Fatalf("list root: folders=%d, materials=%d, trash=%d, err=%v", len(out.Folders), len(out.Materials), out.TrashCount, err)
			}
		}
	})
	b.Run("folder", func(b *testing.B) {
		folder := folderID(0)
		b.ReportAllocs()
		for b.Loop() {
			out, err := service.ListMaterialsAndFolders(folder)
			if err != nil || out.Folder == nil || len(out.Materials) != itemsPerFolder || out.TrashCount != trashItems {
				b.Fatalf("list folder: materials=%d, trash=%d, err=%v", len(out.Materials), out.TrashCount, err)
			}
		}
	})
	b.Run("trash", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := service.ListTrash()
			if err != nil || len(out.Materials) != trashItems {
				b.Fatalf("list trash: materials=%d, err=%v", len(out.Materials), err)
			}
		}
	})
}

func auditStorageWorkspace(b *testing.B, data string) *Workspace {
	b.Helper()
	w, err := OpenWorkspace(data)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(w.Close)
	return w
}

func auditStorageFiles(b *testing.B, root string, files, size, filesPerDir int) {
	b.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0x47}, size)
	for i := range files {
		dir := root
		if filesPerDir > 0 {
			dir = filepath.Join(root, fmt.Sprintf("collection-%04d", i/filesPerDir))
			if i%filesPerDir == 0 {
				if err := os.Mkdir(dir, 0700); err != nil {
					b.Fatal(err)
				}
			}
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%06d.wav", i)), payload, 0600); err != nil {
			b.Fatal(err)
		}
	}
}
