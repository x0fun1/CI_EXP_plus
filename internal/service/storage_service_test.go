package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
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
