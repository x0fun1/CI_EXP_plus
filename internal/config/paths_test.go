package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortableLayoutAndDefaultConfigurationFollowTheExecutable(t *testing.T) {
	app := t.TempDir()
	binary := filepath.Join(app, "CI Trainer.app", "Contents", "MacOS", "CITrainer")
	paths, err := FromExecutable(binary, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Initialize(); err != nil {
		t.Fatal(err)
	}
	if paths.AppRoot != app || paths.DataDir != filepath.Join(app, "data") || paths.LibraryDir() != filepath.Join(app, "library") {
		t.Fatalf("portable folders should be alongside .app: %s, %s, %s", paths.AppRoot, paths.DataDir, paths.LibraryDir())
	}
	if err := paths.SetActiveASRModel("youdao-r2t2"); err != nil {
		t.Fatal(err)
	}
	if err := paths.SetLibraryDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := paths.SetLibraryDir(paths.DefaultLibraryDir); err != nil {
		t.Fatal(err)
	}
	configBytes, err := os.ReadFile(filepath.Join(paths.DataDir, settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	moved, err := FromExecutable(filepath.Join(t.TempDir(), "CITrainer.exe"), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(moved.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moved.DataDir, settingsFile), configBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := moved.Initialize(); err != nil {
		t.Fatal(err)
	}
	if moved.ActiveASRModel() != "youdao-r2t2" || moved.LibraryDir() != moved.DefaultLibraryDir || moved.LibraryDir() == paths.LibraryDir() {
		t.Fatalf("settings lost or default pinned to old location: %s, %s", moved.ActiveASRModel(), moved.LibraryDir())
	}
}
