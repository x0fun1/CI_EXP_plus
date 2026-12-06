package service

import (
	"context"
	"crypto/sha256"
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
