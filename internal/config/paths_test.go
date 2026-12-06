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

func TestMacAppBundleDataLocationsPreservePortableAndInstalledLayouts(t *testing.T) {
	appParent := t.TempDir()
	binary := filepath.Join(appParent, "CI_EXP_plus.app", "Contents", "MacOS", "CITrainer")
	home := t.TempDir()
	portable := macBundlePaths(binary, home, func(string) bool { return false })
	if portable.DataDir != filepath.Join(appParent, "data") || portable.DefaultLibraryDir != filepath.Join(appParent, "library") || portable.LegacyDataDir != "" {
		t.Fatalf("writable portable install should use sibling data: %+v", portable)
	}

	readonly := macBundlePaths(binary, home, func(string) bool { return true })
	wantSupport := filepath.Join(home, "Library", "Application Support", "CI_EXP_plus")
	if readonly.DataDir != filepath.Join(wantSupport, "data") || readonly.DefaultLibraryDir != filepath.Join(wantSupport, "library") ||
		readonly.LegacyDataDir != filepath.Join(appParent, "data") || readonly.LegacyLibraryDir != filepath.Join(appParent, "library") {
		t.Fatalf("read-only app bundle should use support while retaining import sources: %+v", readonly)
	}

	installed := "/Applications/CI_EXP_plus.app/Contents/MacOS/CITrainer"
	if !isMacAppExecutable(installed) || !macInstallUsesApplicationSupport(executableDirectory(installed)) {
		t.Fatal("an app installed in /Applications should use Application Support")
	}
}

func TestMacAppBundleKeepsExistingApplicationSupportDataWhenInstallBecomesWritable(t *testing.T) {
	appParent, home := t.TempDir(), t.TempDir()
	binary := filepath.Join(appParent, "CI_EXP_plus.app", "Contents", "MacOS", "CITrainer")
	supportData := filepath.Join(home, "Library", "Application Support", "CI_EXP_plus", "data")
	if err := os.MkdirAll(supportData, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(supportData, "data.db"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	paths := macBundlePaths(binary, home, func(string) bool { return false })
	if paths.DataDir != supportData {
		t.Fatalf("existing support database should remain the selected data root: %s", paths.DataDir)
	}
}

func TestMacAppBundleRecognizesEveryStandaloneUserDataLocation(t *testing.T) {
	for _, name := range []string{
		"settings.json", "asr-models.json", "credentials.key",
		"material-library-preferences.json", "bin", "backups",
	} {
		t.Run(name, func(t *testing.T) {
			appParent, home := t.TempDir(), t.TempDir()
			binary := filepath.Join(appParent, "CI_EXP_plus.app", "Contents", "MacOS", "CITrainer")
			supportData := filepath.Join(home, "Library", "Application Support", "CI_EXP_plus", "data")
			if err := os.MkdirAll(supportData, 0700); err != nil {
				t.Fatal(err)
			}
			statePath := filepath.Join(supportData, name)
			if name == "bin" || name == "backups" {
				if err := os.Mkdir(statePath, 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(statePath, []byte("existing state"), 0600); err != nil {
				t.Fatal(err)
			}

			paths := macBundlePaths(binary, home, func(string) bool { return false })
			if paths.DataDir != supportData {
				t.Fatalf("existing %s should keep Application Support selected: %s", name, paths.DataDir)
			}
		})
	}
}

func TestMacAppBundleDoesNotSwitchAwayFromSupportDatabase(t *testing.T) {
	appParent, home := t.TempDir(), t.TempDir()
	binary := filepath.Join(appParent, "CI_EXP_plus.app", "Contents", "MacOS", "CITrainer")
	portableData := filepath.Join(appParent, "data")
	supportData := filepath.Join(home, "Library", "Application Support", "CI_EXP_plus", "data")
	for directory, content := range map[string]string{portableData: "older portable db", supportData: "current support db"} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "data.db"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths := macBundlePaths(binary, home, func(string) bool { return false })
	if paths.DataDir != supportData {
		t.Fatalf("an existing Application Support database must stay authoritative when portable data also exists: %s", paths.DataDir)
	}
}

func TestMacAppBundleKeepsPortableFallbackForPartialSupportState(t *testing.T) {
	appParent, home := t.TempDir(), t.TempDir()
	binary := filepath.Join(appParent, "CI_EXP_plus.app", "Contents", "MacOS", "CITrainer")
	portableData := filepath.Join(appParent, "data")
	supportData := filepath.Join(home, "Library", "Application Support", "CI_EXP_plus", "data")
	if err := os.MkdirAll(supportData, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(supportData, "config.json"), []byte(`{"active_asr_model":"sense-voice-small"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(portableData, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(portableData, "data.db"), []byte("portable database"), 0600); err != nil {
		t.Fatal(err)
	}
	paths := macBundlePaths(binary, home, func(string) bool { return false })
	if paths.DataDir != portableData {
		t.Fatalf("a partial Support root should not hide the only complete portable database: %s", paths.DataDir)
	}
}
