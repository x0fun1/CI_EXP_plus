package service

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestStorageChangedPathSurvivesRestartAndResets(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "新目录", "素材库")
	rel := filepath.Join("训练", "文件.wav")
	bits := "complete file"
	var original string
	func() {
		w, err := OpenWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		svc := NewStorageService(w)
		starting, err := svc.GetStorageInfo()
		if err != nil || !starting.IsDefaultLibrary || starting.LibraryBytes != 0 {
			t.Fatalf("initial storage = %+v, %v", starting, err)
		}
		original = starting.DefaultLibraryDir
		storageTestWrite(t, original, rel, bits)
		got, err := svc.ChangeLibraryPath(target)
		if err != nil || got.IsDefaultLibrary || !sameStorageDirectory(got.LibraryDir, target) || got.LibraryBytes != int64(len(bits)) || got.CleanupWarning != "" {
			t.Fatalf("changed storage = %+v, %v", got, err)
		}
		storageTestRead(t, target, rel, bits)
		storageTestEmpty(t, original)
	}()

	w, err := OpenWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	svc := NewStorageService(w)
	got, err := svc.GetStorageInfo()
	if err != nil || got.IsDefaultLibrary || !sameStorageDirectory(got.LibraryDir, target) {
		t.Fatalf("reopened storage = %+v, %v", got, err)
	}
	reset, err := svc.ResetLibraryPathToDefault()
	if err != nil || !reset.IsDefaultLibrary || !sameStorageDirectory(reset.LibraryDir, original) || reset.CleanupWarning != "" {
		t.Fatalf("reset storage = %+v, %v", reset, err)
	}
	storageTestRead(t, original, rel, bits)
	storageTestEmpty(t, target)
}

func TestStorageRejectsNestedAndDataPaths(t *testing.T) {
	w, err := OpenWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	svc := NewStorageService(w)
	start := w.paths.LibraryDir()
	storageTestWrite(t, start, "recording.wav", "source")
	nested := filepath.Join(start, "unsafe")
	for _, path := range []string{nested, filepath.Dir(start), filepath.Join(w.paths.DataDir, "sessions", "unsafe")} {
		if _, err := svc.ChangeLibraryPath(path); err == nil {
			t.Errorf("incorrectly accepted overlapping directory %q", path)
		}
	}
	if _, err := os.Stat(nested); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unsafe destination created: %v", err)
	}
	got, err := svc.ChangeLibraryPath(start + string(filepath.Separator))
	if err != nil || !sameStorageDirectory(start, got.LibraryDir) || got.LibraryBytes != 6 {
		t.Fatalf("no-op storage = %+v, %v", got, err)
	}
	storageTestRead(t, start, "recording.wav", "source")
}

func TestStorageRollsBackWhenConfigCannotBeReplaced(t *testing.T) {
	w, err := OpenWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	start := w.paths.LibraryDir()
	storageTestWrite(t, start, "recording.wav", "source")
	configPath := filepath.Join(w.paths.DataDir, "config.json")
	if err := os.Rename(configPath, configPath+".saved"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(configPath, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "new", "library")
	if _, err := NewStorageService(w).ChangeLibraryPath(target); err == nil {
		t.Fatal("expected to fail writing config")
	}
	if got := w.paths.LibraryDir(); got != start {
		t.Fatalf("config path changed after failed commit: %q", got)
	}
	storageTestRead(t, start, "recording.wav", "source")
	if _, err := os.Stat(filepath.Dir(target)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("created parents must be rolled back; got %v", err)
	}
}

func TestInterruptedLibraryMigrationCanRetry(t *testing.T) {
	const childMarker = "CI_AUDIT_STORAGE_CHILD"
	const content = "verified fixture file in transit"
	name := filepath.Join("训练资料", "原音.wav")
	if os.Getenv(childMarker) == "1" {
		w, err := OpenWorkspace(os.Getenv("CI_AUDIT_STORAGE_DATA"))
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		// Hold the reader gate so the process can be interrupted after writing
		// the copy but before the writer can commit its new library location.
		w.libraryRead.RLock()
		time.AfterFunc(30*time.Second, w.libraryRead.RUnlock)
		if _, err := NewStorageService(w).ChangeLibraryPath(os.Getenv("CI_AUDIT_STORAGE_TARGET")); err != nil {
			t.Fatal(err)
		}
		t.Fatal("child must be interrupted before the new path commits")
	}

	data, target := t.TempDir(), t.TempDir()
	w, err := OpenWorkspace(data)
	if err != nil {
		t.Fatal(err)
	}
	original := w.paths.LibraryDir()
	storageTestWrite(t, original, name, content)
	storageTestWrite(t, target, "keep.txt", "existing target file")
	w.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestInterruptedLibraryMigrationCanRetry$")
	cmd.Env = append(os.Environ(), childMarker+"=1", "CI_AUDIT_STORAGE_DATA="+data, "CI_AUDIT_STORAGE_TARGET="+target)
	var childLog bytes.Buffer
	cmd.Stdout, cmd.Stderr = &childLog, &childLog
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	deadline := time.Now().Add(12 * time.Second)
	for {
		if copied, err := os.ReadFile(filepath.Join(target, name)); err == nil && string(copied) == content {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("child did not reach the interrupted copy: %s", childLog.String())
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("interrupt migration: %v", err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("child unexpectedly completed the migration")
	}
	w = testWorkspace(t, data)
	if got := w.paths.LibraryDir(); !sameStorageDirectory(got, original) {
		t.Fatalf("uncommitted config changed to %q", got)
	}
	storageTestRead(t, original, name, content)
	storageTestRead(t, target, "keep.txt", "existing target file")
	storageTestWrite(t, target, name, "modified destination file")
	if _, err := NewStorageService(w).ChangeLibraryPath(target); err == nil {
		t.Fatal("resuming must not use or overwrite changed destination contents")
	}
	storageTestRead(t, original, name, content)
	storageTestRead(t, target, name, "modified destination file")
	storageTestWrite(t, target, name, content)
	if _, err := NewStorageService(w).ChangeLibraryPath(target); err != nil {
		t.Fatalf("retry after interrupted migration: %v", err)
	}
	storageTestEmpty(t, original)
	storageTestRead(t, target, name, content)
	storageTestRead(t, target, "keep.txt", "existing target file")
}

func TestCommittedLibraryMoveReopensAndCanReset(t *testing.T) {
	data, target := t.TempDir(), t.TempDir()
	const name, content = "practice.wav", "recording kept at both locations"
	var original string
	func() {
		w, err := OpenWorkspace(data)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		original = w.paths.LibraryDir()
		storageTestWrite(t, original, name, content)
		source, err := canonicalStorageDirectory(original)
		if err != nil {
			t.Fatal(err)
		}
		destination, err := canonicalStorageDirectory(target)
		if err != nil {
			t.Fatal(err)
		}
		receipt, _, resume, err := planLibraryMove(filepath.Join(w.root, libraryMoveReceiptName), source, destination)
		if err != nil || resume {
			t.Fatalf("prepare move: resume=%v, err=%v", resume, err)
		}
		copied, err := copyVerifiedTreeForMove(t.Context(), source, destination, receipt.ID, resume)
		if err != nil {
			t.Fatal(err)
		}
		defer copied.close()
		if err := NewStorageService(w).commitLibraryPath(copied, destination); err != nil {
			t.Fatal(err)
		}
		// Interruption after committing a path leaves the old verified copy.
	}()
	w := testWorkspace(t, data)
	if !sameStorageDirectory(w.paths.LibraryDir(), target) {
		t.Fatalf("restart ignored committed path: %q", w.paths.LibraryDir())
	}
	storageTestRead(t, target, name, content)
	storageTestRead(t, original, name, content)
	if _, err := NewStorageService(w).ResetLibraryPathToDefault(); err != nil {
		t.Fatalf("reset after interrupted cleanup: %v", err)
	}
	storageTestRead(t, original, name, content)
	storageTestEmpty(t, target)
	materialFileMissing(t, filepath.Join(w.root, libraryMoveReceiptName))
}
