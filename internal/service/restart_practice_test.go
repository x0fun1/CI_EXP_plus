package service

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

func TestRestartPracticeCreatesIndependentDraftWithMaterialPresets(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	library := NewMaterialService(w)
	studio := NewSessionService(w)
	segments := NewSegmentService(w)
	material := restartTestMaterial(t, w)
	first, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil || first.MaterialID != material.ID {
		t.Fatalf("library draft lost its material link: %+v, %v", first, err)
	}
	if _, err := studio.RestartPractice(first.ID); err == nil || !strings.Contains(err.Error(), "已完成") {
		t.Fatalf("unfinished practice can restart: %v", err)
	}
	if _, err := segments.SetCuePoints(first.ID, []int64{500, 1000}); err != nil {
		t.Fatal(err)
	}
	recording := filepath.Join(w.sessionDir(first.ID), "seg_001.wav")
	writeRestartFixture(t, recording, "recording from the prior practice")
	if _, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path,asr_status,ai_feedback_json)
		VALUES (?,?,1,0,1000,?,'done','{"score":87}')`, uuid.NewString(), first.ID, recording); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.FinishSession(first.ID); err != nil {
		t.Fatal(err)
	}

	second, err := studio.RestartPractice(first.ID)
	if err != nil || second.ID == first.ID || second.MaterialID != material.ID || second.MediaPath != material.MediaPath || second.Status != "draft" {
		t.Fatalf("restart did not create a new draft: %+v, %v", second, err)
	}
	if rows, err := segments.ListSegments(second.ID); err != nil || len(rows) != 0 {
		t.Fatalf("restart copied prior segments: %v, %v", rows, err)
	}
	assertRestartCues(t, segments, second.ID, []int64{500, 1000})
	if _, err := segments.SetCuePoints(second.ID, []int64{1500}); err != nil {
		t.Fatal(err)
	}
	fromLibrary, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertRestartCues(t, segments, first.ID, []int64{500, 1000})
	assertRestartCues(t, segments, fromLibrary.ID, []int64{1500})

	if _, err := segments.SetCuePoints(second.ID, []int64{}); err != nil {
		t.Fatal(err)
	}
	if err := library.SoftDeleteMaterial(material.ID); err != nil {
		t.Fatal(err)
	}
	third, err := studio.RestartPractice(first.ID)
	if err != nil || third.ID == first.ID || third.ID == second.ID {
		t.Fatalf("trashed source did not restart a distinct draft: %+v, %v", third, err)
	}
	assertRestartCues(t, segments, third.ID, []int64{})
	trash, err := library.ListTrash()
	if err != nil || len(trash.Materials) != 1 || trash.Materials[0].ID != material.ID {
		t.Fatalf("restart unexpectedly restored the source: %+v, %v", trash, err)
	}
	if err := library.PermanentDeleteMaterial(material.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.RestartPractice(first.ID); !errors.Is(err, errOriginalMaterialDeleted) {
		t.Fatalf("purged source produced an unexpected result: %v", err)
	}
	if previous, err := studio.GetSession(first.ID); err != nil || previous.Status != "completed" || previous.MaterialID != material.ID {
		t.Fatalf("previous practice changed after repeat and purge: %+v, %v", previous, err)
	}
	if rows, err := segments.ListSegments(first.ID); err != nil || len(rows) != 1 || rows[0].AIFeedbackJSON != `{"score":87}` || rows[0].TargetAudioPath != recording {
		t.Fatalf("previous recording and feedback changed: %v, %v", rows, err)
	}
	if got, err := os.ReadFile(recording); err != nil || string(got) != "recording from the prior practice" {
		t.Fatalf("previous recording file changed: %q, %v", got, err)
	}
}

func TestRestartPracticeFallsBackToLegacyCueFiles(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	studio := NewSessionService(w)
	segments := NewSegmentService(w)
	material := restartTestMaterial(t, w)
	external := filepath.Join(t.TempDir(), "legacy.wav")
	writeRestartFixture(t, external, "old external source")
	for _, source := range []struct{ name, materialID, path string }{
		{"linked library file", material.ID, material.MediaPath},
		{"prelibrary external file", "", external},
	} {
		t.Run(source.name, func(t *testing.T) {
			id := restartTestCompleted(t, w, source.materialID, source.path)
			oldCueFile := filepath.Join(w.sessionDir(id), "cues.json")
			writeRestartFixture(t, oldCueFile, `[450,920]`)
			second, err := studio.RestartPractice(id)
			if err != nil || second.MaterialID != source.materialID || second.MediaPath != source.path {
				t.Fatalf("legacy source not reused: %+v, %v", second, err)
			}
			assertRestartCues(t, segments, second.ID, []int64{450, 920})
			if _, err := segments.SetCuePoints(id, []int64{}); err != nil {
				t.Fatal(err)
			}
			assertRestartCues(t, segments, id, []int64{})
			assertRestartCues(t, segments, second.ID, []int64{450, 920})
			if got, err := os.ReadFile(oldCueFile); err != nil || string(got) != `[450,920]` {
				t.Fatalf("legacy cue file changed: %q, %v", got, err)
			}
		})
	}
}

func TestRestartPracticeRejectsMissingSourcesAndStaleManagedCopies(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	studio := NewSessionService(w)
	material := restartTestMaterial(t, w)
	linked := restartTestCompleted(t, w, material.ID, material.MediaPath)
	if err := os.Remove(material.MediaPath); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.RestartPractice(linked); !errors.Is(err, errOriginalMaterialDeleted) {
		t.Fatalf("missing managed file: %v", err)
	}
	if _, err := w.db.Exec(`DELETE FROM materials WHERE id=?`, material.ID); err != nil {
		t.Fatal(err)
	}
	writeRestartFixture(t, material.MediaPath, "an unregistered stale file")
	if _, err := studio.RestartPractice(linked); !errors.Is(err, errOriginalMaterialDeleted) {
		t.Fatalf("missing material registry entry: %v", err)
	}
	unlinked := restartTestCompleted(t, w, "", material.MediaPath)
	if _, err := studio.RestartPractice(unlinked); !errors.Is(err, errOriginalMaterialDeleted) {
		t.Fatalf("unlinked managed file should not restart: %v", err)
	}
	missingExternal := restartTestCompleted(t, w, "", filepath.Join(t.TempDir(), "missing.wav"))
	if _, err := studio.RestartPractice(missingExternal); err == nil || !strings.Contains(err.Error(), "原声文件已不在本机") {
		t.Fatalf("missing external source: %v", err)
	}
	if rows, err := studio.ListSessions(); err != nil || len(rows) != 3 {
		t.Fatalf("failed restarts created rows: %v, %v", rows, err)
	}
}

func assertRestartCues(t *testing.T, service *SegmentService, id string, want []int64) {
	t.Helper()
	if got, err := service.GetCuePoints(id); err != nil || got == nil || !slices.Equal(got, want) {
		t.Fatalf("practice %s: cues = %v, want %v, err = %v", id, got, want, err)
	}
}

func restartTestMaterial(t *testing.T, w *Workspace) model.Material {
	t.Helper()
	id := uuid.NewString()
	stored := id + ".wav"
	path := filepath.Join(w.paths.LibraryDir(), stored)
	writeRestartFixture(t, path, "managed source fixture")
	if _, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,media_type,duration_ms) VALUES (?,'fixture.wav',?,'audio',3000)`, id, stored); err != nil {
		t.Fatal(err)
	}
	return model.Material{ID: id, MediaPath: path}
}

func restartTestCompleted(t *testing.T, w *Workspace, materialID, path string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := w.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status,material_id)
		VALUES (?,'Old practice',?,'audio',3000,'completed',?)`, id, path, materialID); err != nil {
		t.Fatal(err)
	}
	return id
}

func writeRestartFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}
