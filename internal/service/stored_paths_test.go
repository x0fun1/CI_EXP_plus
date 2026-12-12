package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ci-trainer/internal/media"
	"github.com/google/uuid"
)

func TestLegacyStoredPathUpgradePreservesHistoryAndExternalMedia(t *testing.T) {
	parent := t.TempDir()
	newRoot := filepath.Join(parent, "便携数据")
	legacyRoot := filepath.Join(parent, "legacy-data")
	lib := filepath.Join(newRoot, materialDirectory)
	managedID, externalID, sessionID, segmentID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	oldMaterial := filepath.Join(legacyRoot, materialDirectory, "旧文件夹", "原声.wav")
	newMaterial := filepath.Join(lib, "旧文件夹", "原声.wav")
	external := filepath.Join(parent, "引用的原声.wav")
	legacyRecording := sessionStoredPath(sessionID, "seg_001.wav")
	oldRecording := filepath.Join(legacyRoot, filepath.FromSlash(legacyRecording))
	newRecording := filepath.Join(newRoot, filepath.FromSlash(legacyRecording))
	oldMerged := filepath.Join(legacyRoot, filepath.FromSlash(sessionStoredPath(sessionID, mergedReviewName)))
	newMerged := filepath.Join(newRoot, filepath.FromSlash(sessionStoredPath(sessionID, mergedReviewName)))
	for path, content := range map[string]string{newMaterial: "source", external: "external", newRecording: "recording", newMerged: "merged"} {
		writeRestartFixture(t, path, content)
	}
	// Build the actual version-4 layout from the current schema, then reopen with
	// the normal database upgrade and the same normalization hook used at startup.
	initial, err := OpenWorkspace(newRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initial.db.Exec(`ALTER TABLE materials DROP COLUMN legacy_external_path;
		ALTER TABLE materials RENAME COLUMN stored_path TO media_path;
		PRAGMA user_version=4`); err != nil {
		initial.Close()
		t.Fatal(err)
	}
	if _, err := initial.db.Exec(`INSERT INTO materials (id,name,media_path,media_type,duration_ms,is_deleted,cue_points_json)
		VALUES (?,'Managed',?,'audio',2000,1,'[650]'),(?,'External',?,'audio',2000,1,NULL)`, managedID, oldMaterial, externalID, external); err != nil {
		initial.Close()
		t.Fatal(err)
	}
	if _, err := initial.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status,material_id,cue_points_json,merged_audio_path)
		VALUES (?,'Historical',?,'audio',2000,'completed',?,'[450]',?)`, sessionID, oldMaterial, managedID, oldMerged); err != nil {
		initial.Close()
		t.Fatal(err)
	}
	if _, err := initial.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path,asr_status,ai_feedback_json)
		VALUES (?,?,1,0,1000,?,'done','{"score":91}')`, segmentID, sessionID, oldRecording); err != nil {
		initial.Close()
		t.Fatal(err)
	}
	initial.Close()
	w := testWorkspace(t, newRoot)
	for range 2 {
		if err := w.normalizeStoredPaths(w.ctx, legacyRoot); err != nil {
			t.Fatal(err)
		}
	}
	assertMaterialPath := func(id, stored, legacy string) {
		t.Helper()
		var got, external string
		if err := w.db.QueryRow(`SELECT stored_path,legacy_external_path FROM materials WHERE id=?`, id).Scan(&got, &external); err != nil || got != stored || external != legacy {
			t.Fatalf("material %s: paths = %q / %q; want %q / %q, error = %v", id, got, external, stored, legacy, err)
		}
	}
	assertMaterialPath(managedID, "旧文件夹/原声.wav", "")
	assertMaterialPath(externalID, "", external)
	var source, merged, recording string
	if err := w.db.QueryRow(`SELECT s.media_path,s.merged_audio_path,g.target_audio_path FROM sessions s JOIN segments g ON g.session_id=s.id WHERE s.id=?`, sessionID).
		Scan(&source, &merged, &recording); err != nil || source != "" || merged != sessionStoredPath(sessionID, mergedReviewName) || recording != legacyRecording {
		t.Fatalf("history paths = %q / %q / %q, error = %v", source, merged, recording, err)
	}
	studio, segments := NewSessionService(w), NewSegmentService(w)
	assertRestartCues(t, segments, sessionID, []int64{450})
	if session, err := studio.GetSession(sessionID); err != nil || session.MediaPath != newMaterial || session.MergedAudioPath != newMerged {
		t.Fatalf("historical session not rebased: %+v, %v", session, err)
	}
	if got, err := segments.ListSegments(sessionID); err != nil || len(got) != 1 || got[0].TargetAudioPath != newRecording || got[0].AIFeedbackJSON != `{"score":91}` {
		t.Fatalf("historical recording not rebased or feedback changed: %+v, %v", got, err)
	}
	if draft, err := studio.RestartPractice(sessionID); err != nil || draft.MediaPath != newMaterial || draft.MaterialID != managedID {
		t.Fatalf("trashed history cannot restart: %+v, %v", draft, err)
	} else {
		assertRestartCues(t, segments, draft.ID, []int64{650})
	}
	assertPortableMedia(t, w, "source", sessionID, "source")
	assertPortableMedia(t, w, "recording", segmentID, "recording")
	store := NewMaterialService(w)
	for _, id := range []string{managedID, externalID} {
		if err := store.PermanentDeleteMaterial(id); err != nil {
			t.Fatal(err)
		}
	}
	materialFileMissing(t, newMaterial)
	if got := string(materialFileBytes(t, external)); got != "external" {
		t.Fatalf("external source changed: %q", got)
	}
	writeRestartFixture(t, newMaterial, "stale orphan")
	if _, err := studio.RestartPractice(sessionID); !errors.Is(err, errOriginalMaterialDeleted) {
		t.Fatalf("dangling material link accepted a stale copy: %v", err)
	}
	if got := portableMediaResponse(w, "source", sessionID); got.Code != http.StatusNotFound {
		t.Fatalf("purged source response = %d", got.Code)
	}
	assertPortableMedia(t, w, "recording", segmentID, "recording")
}

func TestPortableRecordingsAndReviewSurviveMovingData(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := media.Tool(tool); err != nil {
			t.Skip(err)
		}
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "original workspace")
	w, err := OpenWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if w != nil {
			w.Close()
		}
	})
	source := filepath.Join(parent, "原声.wav")
	writeReviewFixture(t, source, []reviewInput{{samples: 3200, value: 1600}})
	studio, segments := NewSessionService(w), NewSegmentService(w)
	session, err := studio.CreateSession(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := segments.SetCuePoints(session.ID, []int64{70}); err != nil {
		t.Fatal(err)
	}
	wav := materialFileBytes(t, source)
	segment, err := segments.SaveRecording(session.ID, 0, session.DurationMs, base64.StdEncoding.EncodeToString(wav))
	if err != nil {
		t.Fatal(err)
	}
	assertMP3(t, w, segment.TargetAudioPath)
	recorded := materialFileBytes(t, segment.TargetAudioPath)
	movedLibrary := filepath.Join(parent, "素材库迁移")
	if _, err := NewStorageService(w).ChangeLibraryPath(movedLibrary); err != nil {
		t.Fatal(err)
	}
	materialFileMissing(t, session.MediaPath)
	assertPortableMedia(t, w, "source", session.ID, string(wav))
	if _, err := studio.CompatibleSource(session.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.review.ProcessSessionForReview(session.ID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, session.ID)
	state, err := w.review.GetReviewProgress(session.ID)
	if err != nil || state.Stage != "awaiting_model" || state.MergedAudioPath == "" {
		t.Fatalf("review after moving the library: %+v, %v", state, err)
	}
	mergedAudio := materialFileBytes(t, state.MergedAudioPath)
	var material, external, rawSource, rawRecording, rawMerged string
	if err := w.db.QueryRow(`SELECT m.stored_path,m.legacy_external_path,s.media_path,g.target_audio_path,s.merged_audio_path
		FROM sessions s JOIN materials m ON m.id=s.material_id JOIN segments g ON g.session_id=s.id WHERE s.id=?`, session.ID).
		Scan(&material, &external, &rawSource, &rawRecording, &rawMerged); err != nil || material != session.MaterialID+".wav" || external != "" || rawSource != "" ||
		rawRecording != recordingStoredPath(session.ID, 1) || rawMerged != sessionStoredPath(session.ID, mergedMP3Name) {
		t.Fatalf("new rows did not store relative paths: %q %q %q %q %q, error = %v", material, external, rawSource, rawRecording, rawMerged, err)
	}
	started, resume := make(chan struct{}), make(chan struct{})
	var startOnce, resumeOnce sync.Once
	defer resumeOnce.Do(func() { close(resume) })
	w.review.acquireModel = readyTestReviewModel
	w.review.newEngine = func(context.Context, string) (ASREngine, error) {
		return testReviewEngine{transcribe: func(ctx context.Context, _ reviewClip) (string, error) {
			startOnce.Do(func() { close(started) })
			select {
			case <-resume:
				return "fixture transcript", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}}, nil
	}
	if err := w.review.ProcessSessionForReview(session.ID); err != nil {
		t.Fatal(err)
	}
	waitReviewSignal(t, started, "transcription from cached audio")
	reset := make(chan error, 1)
	go func(workspace *Workspace) {
		_, err := NewStorageService(workspace).ResetLibraryPathToDefault()
		reset <- err
	}(w)
	select {
	case err := <-reset:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("switching libraries blocked on transcription despite having cached audio")
	}
	if state, err := w.review.GetReviewProgress(session.ID); err != nil || state.Stage != "transcribing" {
		t.Fatalf("moving the library interrupted recognition: %+v, %v", state, err)
	}
	resumeOnce.Do(func() { close(resume) })
	waitReview(t, w.review, session.ID)
	if state, err := w.review.GetReviewProgress(session.ID); err != nil || state.Stage != "completed" {
		t.Fatalf("recognition did not finish after moving the library: %+v, %v", state, err)
	}
	w.Close()
	w = nil
	newRoot := filepath.Join(parent, "移动后的工作目录")
	if err := os.Rename(root, newRoot); err != nil {
		t.Fatal(err)
	}
	w, err = OpenWorkspace(newRoot)
	if err != nil {
		t.Fatal(err)
	}
	assertPortableMedia(t, w, "source", session.ID, string(wav))
	assertPortableMedia(t, w, "recording", segment.ID, string(recorded))
	assertRestartCues(t, NewSegmentService(w), session.ID, []int64{70})
	exports := NewExportService(w)
	history, tracks, err := exports.material(session.ID)
	if err != nil || history.MergedAudioPath != filepath.Join(w.sessionDir(session.ID), mergedMP3Name) || !strings.HasPrefix(history.MediaPath, newRoot) {
		t.Fatalf("export did not resolve relocated files: %+v, %v", history, err)
	}
	destination := filepath.Join(parent, "relocated review.mp3")
	if err := exports.writeMergedAudio(destination, history, tracks); err != nil {
		t.Fatal(err)
	}
	if got := materialFileBytes(t, destination); !bytes.Equal(got, mergedAudio) {
		t.Fatal("reopening moved workspaces did not preserve the exact merged MP3")
	}
	if err := exports.checkDestination(filepath.Join(w.paths.LibraryDir(), "output.wav"), history, tracks); err == nil {
		t.Fatal("export allowed overwriting an application library directory")
	}
}

func TestStoredMediaPathsCannotEscapeTheirOwningDirectories(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	materialID := uuid.NewString()
	outside := filepath.Join(w.root, "external.wav")
	writeRestartFixture(t, outside, "not managed by this library")
	if _, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,media_type,is_deleted)
		VALUES (?,'Invalid','../external.wav','audio',1)`, materialID); err != nil {
		t.Fatal(err)
	}
	first := restartTestCompleted(t, w, materialID, "")
	otherSession := uuid.NewString()
	path := recordingStoredPath(otherSession, 1)
	writeRestartFixture(t, filepath.Join(w.root, filepath.FromSlash(path)), "a different practice")
	segment := uuid.NewString()
	if _, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path)
		VALUES (?,?,1,0,500,?)`, segment, first, path); err != nil {
		t.Fatal(err)
	}
	if response := portableMediaResponse(w, "source", first); response.Code != http.StatusNotFound {
		t.Fatalf("source traversal response: %d", response.Code)
	}
	if response := portableMediaResponse(w, "recording", segment); response.Code != http.StatusNotFound {
		t.Fatalf("recording escaped its session: %d", response.Code)
	}
	if err := NewMaterialService(w).PermanentDeleteMaterial(materialID); err == nil {
		t.Fatal("purge accepted an invalid relative path")
	}
	if contents := string(materialFileBytes(t, outside)); contents != "not managed by this library" {
		t.Fatalf("outside file changed: %q", contents)
	}
}

func TestLibraryMovePreservesLegacyExternalReferences(t *testing.T) {
	for _, which := range []string{"standalone source in destination", "linked legacy material in destination", "standalone source in old library"} {
		t.Run(which, func(t *testing.T) {
			parent := t.TempDir()
			w := testWorkspace(t, filepath.Join(parent, "data"))
			original := w.paths.LibraryDir()
			destination := filepath.Join(parent, "other library")
			folder := destination
			if which == "standalone source in old library" {
				folder = original
			}
			external := filepath.Join(folder, "earlier source.wav")
			writeRestartFixture(t, external, "legacy original")
			materialID := ""
			if which == "linked legacy material in destination" {
				materialID = uuid.NewString()
				if _, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,legacy_external_path,media_type,is_deleted)
					VALUES (?,'External','',?,'audio',1)`, materialID, external); err != nil {
					t.Fatal(err)
				}
			}
			id := restartTestCompleted(t, w, materialID, external)
			if err := w.normalizeStoredPaths(w.ctx, ""); err != nil {
				t.Fatal(err)
			}
			assertPortableMedia(t, w, "source", id, "legacy original")
			if _, err := NewStorageService(w).ChangeLibraryPath(destination); err == nil || !strings.Contains(err.Error(), "外部文件") {
				t.Fatalf("library move did not protect the legacy path: %v", err)
			}
			if w.paths.LibraryDir() != original {
				t.Fatal("rejected migration changed the active library")
			}
			assertPortableMedia(t, w, "source", id, "legacy original")
		})
	}
}

func portableMediaResponse(w *Workspace, kind, id string) *httptest.ResponseRecorder {
	const host = "localhost"
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/fixture-token/media/"+kind+"/"+id, nil)
	w.mediaHandler("fixture-token", host).ServeHTTP(res, req)
	return res
}

func assertPortableMedia(t *testing.T, w *Workspace, kind, id, expected string) {
	t.Helper()
	res := portableMediaResponse(w, kind, id)
	if res.Code != http.StatusOK || res.Body.String() != expected {
		t.Fatalf("portable %s response = %d, bytes = %d, expected = %d", kind, res.Code, res.Body.Len(), len(expected))
	}
}
