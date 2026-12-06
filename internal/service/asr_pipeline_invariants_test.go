package service

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

func TestReviewPadsShortVideoAudioToExactSourceSpans(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := media.Tool(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	w := testWorkspace(t, filepath.Join(root, "data"))
	source := filepath.Join(root, "短音轨视频.mp4")
	if _, err := media.Run(w.ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i",
		"color=c=black:s=32x32:r=10:d=1", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=0.2", "-map", "0:v:0", "-map", "1:a:0",
		"-c:v", "mpeg4", "-c:a", "aac", source); err != nil {
		t.Fatal(err)
	}
	info, err := media.Probe(w.ctx, source)
	if err != nil || info.Type != "video" || info.DurationMs != 1000 {
		t.Fatalf("fixture media = %+v, %v", info, err)
	}
	id := uuid.NewString()
	if _, err := w.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status)
		VALUES (?,'Short audio track',?,'video',1000,'completed')`, id, source); err != nil {
		t.Fatal(err)
	}
	targets := []reviewInput{{samples: 1001, value: 1888}, {samples: 997, value: -4111}}
	for i, interval := range [][3]int{{1, 100, 300}, {4, 800, 1000}} {
		path := filepath.Join(root, uuid.NewString()+".wav")
		writeReviewFixture(t, path, targets[i:i+1])
		if _, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path)
			VALUES (?,?,?,?,?,?)`, uuid.NewString(), id, interval[0], interval[1], interval[2], path); err != nil {
			t.Fatal(err)
		}
	}
	w.review.acquireModel = func() (model.ASRModelInfo, func(), error) { return model.ASRModelInfo{}, nil, errNoActiveASRModel }
	if err := w.review.ProcessSessionForReview(id); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, id)
	state, err := w.review.GetReviewProgress(id)
	if err != nil || state.Stage != "awaiting_model" {
		t.Fatalf("legal source interval without audio must not prevent review: %+v, %v", state, err)
	}
	segments, err := db.Segments(w.ctx, w.db, id)
	if err != nil || len(segments) != 2 {
		t.Fatalf("fused intervals = %+v, %v", segments, err)
	}
	first, second := segments[0], segments[1]
	if first.MergedSourceEndSample != 3200 || first.MergedTargetEndSample != 4201 || second.MergedSourceEndSample != 7401 || second.MergedTargetEndSample != 8398 {
		t.Fatalf("unexpected exact boundaries: %+v", segments)
	}
	wave, err := openReviewWave(state.MergedAudioPath)
	if err != nil {
		t.Fatal(err)
	}
	defer wave.file.Close()
	pcm := make([]byte, wave.samples*2)
	if _, err := wave.file.ReadAt(pcm, wave.dataOffset); err != nil {
		t.Fatal(err)
	}
	nonzero := func(b byte) bool { return b != 0 }
	if !slices.ContainsFunc(pcm[:2000], nonzero) || slices.ContainsFunc(pcm[2*2944:2*3200], nonzero) || slices.ContainsFunc(pcm[2*4201:2*7401], nonzero) {
		t.Fatal("the recorded source must remain audible and only missing source samples should be silent")
	}
	for i, segment := range segments {
		cut := filepath.Join(t.TempDir(), "target.wav")
		if err := wave.cut(w.ctx, cut, segment.MergedSourceEndSample, segment.MergedTargetEndSample); err != nil {
			t.Fatal(err)
		}
		if err := checkReviewSamples(cut, targets[i]); err != nil {
			t.Fatalf("target %d alignment: %v", segment.SeqIndex, err)
		}
	}
}

func TestReviewRejectsInvalidStoredIntervalsBeforeMerge(t *testing.T) {
	for _, tc := range []struct {
		name, column string
		value        int
	}{
		{"duplicate sequence", "seq_index", 1}, {"zero sequence", "seq_index", 0},
		{"overlap", "source_start_ms", 70}, {"out of bounds", "source_end_ms", 280}, {"zero length", "source_end_ms", 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, id, _, _ := reviewFixture(t)
			if _, err := w.db.Exec(`UPDATE segments SET `+tc.column+`=? WHERE session_id=? AND seq_index=2`, tc.value, id); err != nil {
				t.Fatal(err)
			}
			acquired := false
			w.review.acquireModel = func() (model.ASRModelInfo, func(), error) {
				acquired = true
				return model.ASRModelInfo{}, nil, errNoActiveASRModel
			}
			if err := w.review.ProcessSessionForReview(id); err != nil {
				t.Fatal(err)
			}
			waitReview(t, w.review, id)
			state, err := w.review.GetReviewProgress(id)
			if err != nil || state.Stage != "error" || state.Percent != 0 || acquired {
				t.Fatalf("invalid input reached merge/ASR: %+v, acquired=%t, err=%v", state, acquired, err)
			}
			assertFusionUnpublished(t, w, id)
		})
	}
}

func TestReviewDoesNotStartASRWhenFusionPersistenceFails(t *testing.T) {
	w, id, _, _ := reviewFixture(t)
	if _, err := w.db.Exec(`CREATE TRIGGER audit_fusion_abort BEFORE UPDATE OF merged_target_end_sample ON segments
		WHEN NEW.seq_index=2 BEGIN SELECT RAISE(ABORT,'fixture merge publish rejected'); END`); err != nil {
		t.Fatal(err)
	}
	acquired := false
	w.review.acquireModel = func() (model.ASRModelInfo, func(), error) {
		acquired = true
		return model.ASRModelInfo{}, nil, errNoActiveASRModel
	}
	if err := w.review.ProcessSessionForReview(id); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, id)
	state, err := w.review.GetReviewProgress(id)
	if err != nil || state.Stage != "error" || !strings.Contains(state.ErrorMsg, "fixture merge publish rejected") || acquired {
		t.Fatalf("failed publication reached ASR: %+v, acquired=%t, err=%v", state, acquired, err)
	}
	assertFusionUnpublished(t, w, id)
}

func TestReviewKeepsValidatedLegacyShortenedCache(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	id := uuid.NewString()
	if err := os.MkdirAll(w.sessionDir(id), 0700); err != nil {
		t.Fatal(err)
	}
	path := w.mergedReviewPath(id)
	writeReviewFixture(t, path, []reviewInput{{160, 400}, {80, 800}})
	session := model.Session{ID: id, DurationMs: 300, MergedAudioPath: path, Status: "completed"}
	// An older FFmpeg run recorded 10 ms of actual source audio for a 200 ms span.
	// Its two measured ranges are still valid even though the original is gone.
	segments := []model.Segment{{SessionID: id, SeqIndex: 1, SourceStartMs: 100, SourceEndMs: 300,
		MergedSourceEndMs: 10, MergedTargetStartMs: 10, MergedTargetEndMs: 15, MergedSourceEndSample: 160, MergedTargetEndSample: 240}}
	wave, err := w.review.mergeAudio(w.ctx, session, segments, func(int) { t.Fatal("legacy cache was discarded") })
	if err != nil {
		t.Fatal(err)
	}
	defer wave.file.Close()
	if wave.samples != 240 {
		t.Fatalf("legacy cache length = %d samples", wave.samples)
	}
}

func assertFusionUnpublished(t *testing.T, w *Workspace, id string) {
	t.Helper()
	session, err := db.Session(w.ctx, w.db, id)
	if err != nil || session.MergedAudioPath != "" {
		t.Fatalf("uncommitted merge path published: %q, %v", session.MergedAudioPath, err)
	}
	segments, err := db.Segments(w.ctx, w.db, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, segment := range segments {
		if segment.MergedSourceEndSample != 0 || segment.MergedTargetEndSample != 0 || segment.MergedSourceEndMs != 0 || segment.MergedTargetEndMs != 0 {
			t.Fatalf("uncommitted bounds published: %+v", segment)
		}
	}
	if _, err := os.Stat(w.mergedReviewPath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uncommitted final WAV exists or could not be checked: %v", err)
	}
}
