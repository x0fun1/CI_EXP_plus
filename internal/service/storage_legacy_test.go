package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"ci-trainer/internal/config"
	"ci-trainer/internal/db"
	"github.com/google/uuid"
)

func TestPortableStartupImportsLegacyWithoutChangingSource(t *testing.T) {
	for _, live := range []bool{false, true} {
		name := "closed database"
		if live {
			name = "committed WAL"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			legacyRoot, appRoot := t.TempDir(), t.TempDir()
			paths, err := config.FromExecutable(filepath.Join(appRoot, "CITrainer.exe"), "")
			if err != nil {
				t.Fatal(err)
			}
			oldDB := filepath.Join(legacyRoot, "data.db")
			legacy, err := db.Open(ctx, oldDB)
			if err != nil {
				t.Fatal(err)
			}
			defer legacy.Close()
			legacy.SetMaxOpenConns(1)
			if _, err := legacy.Exec(`PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
				t.Fatal(err)
			}
			materialID, sessionID, segmentID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			oldMedia := filepath.Join(legacyRoot, "materials", "子目录", "原声.wav")
			oldRecording := filepath.Join(legacyRoot, filepath.FromSlash(recordingStoredPath(sessionID, 1)))
			for file, content := range map[string]string{
				oldMedia: "material bytes", oldRecording: "recording bytes", filepath.Join(legacyRoot, "models", "sense-voice-small", "tokens.txt"): "test vocabulary",
				filepath.Join(legacyRoot, "asr-models.json"): `{"active_asr_model":"sense-voice-small"}`,
			} {
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := legacy.Exec(`INSERT INTO materials (id,name,stored_path,media_type,duration_ms,is_deleted,cue_points_json) VALUES (?,?,?,?,?,1,'[1800]')`, materialID, "原声.wav", oldMedia, "audio", 4000); err != nil {
				t.Fatal(err)
			}
			if _, err := legacy.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,material_id,status,cue_points_json) VALUES (?,?,?,?,?,?,'completed','[1800]')`, sessionID, "旧练习", oldMedia, "audio", 4000, materialID); err != nil {
				t.Fatal(err)
			}
			if _, err := legacy.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path) VALUES (?,?,1,0,1800,?)`, segmentID, sessionID, oldRecording); err != nil {
				t.Fatal(err)
			}
			if live {
				if wal, err := os.Stat(oldDB + "-wal"); err != nil || wal.Size() <= 32 {
					t.Fatalf("expected live WAL frames: %v", err)
				}
			} else if err := legacy.Close(); err != nil {
				t.Fatal(err)
			}
			before := legacyDBFingerprints(t, legacyRoot)
			w, err := openWorkspacePaths(paths, legacyRoot)
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			if after := legacyDBFingerprints(t, legacyRoot); !reflect.DeepEqual(before, after) {
				t.Fatalf("legacy database files changed: before %+v, after %+v", before, after)
			}
			session, err := NewSessionService(w).GetSession(sessionID)
			if err != nil || session.MediaPath != filepath.Join(paths.DefaultLibraryDir, "子目录", "原声.wav") {
				t.Fatalf("legacy session did not follow imported material: %+v, %v", session, err)
			}
			cuts, err := NewSegmentService(w).ListSegments(sessionID)
			if err != nil || len(cuts) != 1 || cuts[0].TargetAudioPath != filepath.Join(paths.DataDir, filepath.FromSlash(recordingStoredPath(sessionID, 1))) {
				t.Fatalf("legacy recording did not follow portable data: %+v, %v", cuts, err)
			}
			var stored, cues string
			var deleted bool
			if err := w.db.QueryRow(`SELECT stored_path,cue_points_json,is_deleted FROM materials WHERE id=?`, materialID).Scan(&stored, &cues, &deleted); err != nil || stored != "子目录/原声.wav" || cues != "[1800]" || !deleted {
				t.Fatalf("legacy material state: %q %q %t, %v", stored, cues, deleted, err)
			}
			for path, expected := range map[string]string{session.MediaPath: "material bytes", cuts[0].TargetAudioPath: "recording bytes", oldMedia: "material bytes", oldRecording: "recording bytes"} {
				if data, err := os.ReadFile(path); err != nil || string(data) != expected {
					t.Fatalf("%s: %q, %v", path, data, err)
				}
			}
			if w.paths.ActiveASRModel() != senseVoiceID {
				t.Fatal("model selection did not migrate into config.json")
			}
		})
	}
}

func TestMacApplicationSupportImportsOldBundleDataWithoutRemovingIt(t *testing.T) {
	ctx := context.Background()
	appParent, home := t.TempDir(), t.TempDir()
	legacyRoot := filepath.Join(appParent, "data")
	paths := &config.Paths{
		AppRoot:           filepath.Join(home, "Library", "Application Support", "CI_EXP_plus"),
		DataDir:           filepath.Join(home, "Library", "Application Support", "CI_EXP_plus", "data"),
		DefaultLibraryDir: filepath.Join(home, "Library", "Application Support", "CI_EXP_plus", "library"),
		LegacyDataDir:     legacyRoot,
		LegacyLibraryDir:  filepath.Join(appParent, "library"),
	}
	materialID, sessionID := uuid.NewString(), uuid.NewString()
	oldMedia := filepath.Join(paths.LegacyLibraryDir, "真题", "speech.wav")
	legacyConfig, err := json.Marshal(struct {
		ActiveASRModel string `json:"active_asr_model"`
		LibraryPath    string `json:"library_path"`
	}{"sense-voice-small", paths.LegacyLibraryDir})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(legacyRoot, "config.json"):                               string(legacyConfig),
		filepath.Join(legacyRoot, "material-library-preferences.json"):         `{"sortBy":"name","direction":"asc"}`,
		filepath.Join(legacyRoot, "models", "sense-voice-small", "tokens.txt"): "model vocabulary",
		filepath.Join(legacyRoot, "bin", "ffmpeg"):                             "ffmpeg payload",
		filepath.Join(legacyRoot, "backups", "user-snapshot.db"):               "user backup",
		oldMedia: "original audio bytes",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	legacy, err := db.Open(ctx, filepath.Join(legacyRoot, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`INSERT INTO materials(id,name,stored_path,media_type,duration_ms) VALUES(?,?,?,?,?)`,
		materialID, "speech.wav", oldMedia, "audio", 12000); err != nil {
		legacy.Close()
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`INSERT INTO sessions(id,title,media_path,media_type,duration_ms,material_id,status)
		VALUES(?,?,?,?,?,?,?)`, sessionID, "Legacy session", oldMedia, "audio", 12000, materialID, "completed"); err != nil {
		legacy.Close()
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	beforeDB := legacyDBFingerprints(t, legacyRoot)
	beforeFiles := make(map[string][]byte, len(files))
	for path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		beforeFiles[path] = data
	}

	w, err := openWorkspacePaths(paths, legacyRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if paths.DataDir == legacyRoot || paths.LibraryDir() != paths.DefaultLibraryDir {
		t.Fatalf("migration did not select the new Application Support roots: data=%s library=%s", paths.DataDir, paths.LibraryDir())
	}
	if w.paths.ActiveASRModel() != "sense-voice-small" {
		t.Fatalf("model selection was not preserved: %q", w.paths.ActiveASRModel())
	}
	var persistedConfig struct {
		LibraryPath string `json:"library_path"`
	}
	configBytes, readErr := os.ReadFile(filepath.Join(paths.DataDir, "config.json"))
	decodeErr := json.Unmarshal(configBytes, &persistedConfig)
	if readErr != nil || decodeErr != nil || persistedConfig.LibraryPath != "" {
		t.Fatalf("legacy default library path was not made relocatable: %s, read=%v decode=%v", configBytes, readErr, decodeErr)
	}
	var storedPath, mediaPath string
	if err := w.db.QueryRow(`SELECT stored_path FROM materials WHERE id=?`, materialID).Scan(&storedPath); err != nil || storedPath != filepath.ToSlash(filepath.Join("真题", "speech.wav")) {
		t.Fatalf("material path was not relocated: %q, %v", storedPath, err)
	}
	if err := w.db.QueryRow(`SELECT media_path FROM sessions WHERE id=?`, sessionID).Scan(&mediaPath); err != nil || mediaPath != "" {
		t.Fatalf("session should use its migrated material identity: %q, %v", mediaPath, err)
	}
	for source, expected := range beforeFiles {
		if actual, err := os.ReadFile(source); err != nil || string(actual) != string(expected) {
			t.Fatalf("source data was altered at %s: %q, %v", source, actual, err)
		}
	}
	if after := legacyDBFingerprints(t, legacyRoot); !reflect.DeepEqual(beforeDB, after) {
		t.Fatalf("source database was changed: before %+v, after %+v", beforeDB, after)
	}
	for destination, expected := range map[string]string{
		filepath.Join(paths.DefaultLibraryDir, "真题", "speech.wav"):                "original audio bytes",
		filepath.Join(paths.DataDir, "material-library-preferences.json"):         `{"sortBy":"name","direction":"asc"}`,
		filepath.Join(paths.DataDir, "models", "sense-voice-small", "tokens.txt"): "model vocabulary",
		filepath.Join(paths.DataDir, "bin", "ffmpeg"):                             "ffmpeg payload",
		filepath.Join(paths.DataDir, "backups", "user-snapshot.db"):               "user backup",
	} {
		data, err := os.ReadFile(destination)
		if err != nil || string(data) != expected {
			t.Fatalf("migrated data was not preserved at %s: %q, %v", destination, data, err)
		}
	}
}

func legacyDBFingerprints(t *testing.T, dir string) map[string][sha256.Size]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "data.db*"))
	if err != nil {
		t.Fatal(err)
	}
	fingerprints := make(map[string][sha256.Size]byte, len(files))
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fingerprints[filepath.Base(path)] = sha256.Sum256(data)
	}
	return fingerprints
}
