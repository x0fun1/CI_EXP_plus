package service

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

// BenchmarkAuditReviewMerge measures a real cold merge, including the commit
// and WAV validation, with no model load, event delivery, or fixture creation.
func BenchmarkAuditReviewMerge(b *testing.B) {
	for _, fixture := range []struct {
		name  string
		pairs int
		aac   bool
	}{{"pcm_04_pairs", 4, false}, {"pcm_16_pairs", 16, false}, {"aac_16_pairs", 16, true}} {
		b.Run(fixture.name, func(b *testing.B) {
			w, session, segments := auditReviewFixture(b, fixture.pairs, fixture.aac)
			b.ReportAllocs()
			var size int64
			for b.Loop() {
				wave, err := w.review.mergeAudio(w.ctx, session, segments, func(int) {})
				if err != nil {
					b.Fatal(err)
				}
				if err := wave.file.Close(); err != nil {
					b.Fatal(err)
				}
				if pcm := 2 * wave.samples; size != 0 && pcm != size {
					b.Fatalf("unchanged input produced %d PCM bytes, previous operation had %d", pcm, size)
				} else {
					size = pcm
				}
				b.StopTimer()
				if err := os.Remove(w.mergedReviewPath(session.ID)); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
			b.SetBytes(size)
		})
	}
}

// Point these variables at already installed production models. This optional
// run does not download weights or infer against a user's practice recordings.
func BenchmarkAuditCachedASRReview(b *testing.B) {
	for _, fixture := range []struct{ id, modelEnv string }{
		{senseVoiceID, "CI_TRAINER_AUDIT_SENSEVOICE_DIR"},
		{youdaoID, "CI_TRAINER_AUDIT_YOUDAO_DIR"},
	} {
		b.Run(fixture.id, func(b *testing.B) {
			dir := os.Getenv(fixture.modelEnv)
			if dir == "" {
				b.Skip("set " + fixture.modelEnv + " to the installed model directory")
			}
			if !filepath.IsAbs(dir) {
				b.Fatal("model directory must be absolute")
			}
			w, session, segments := auditReviewFixture(b, 1, false)
			wave, err := w.review.mergeAudio(w.ctx, session, segments, func(int) {})
			if err != nil {
				b.Fatal(err)
			}
			if err := wave.file.Close(); err != nil {
				b.Fatal(err)
			}
			session, err = db.Session(w.ctx, w.db, session.ID)
			if err != nil {
				b.Fatal(err)
			}
			if err := w.paths.SetActiveASRModel(fixture.id); err != nil {
				b.Fatal(err)
			}
			w.review.acquireModel = func() (model.ASRModelInfo, func(), error) {
				return model.ASRModelInfo{ID: fixture.id, ModelDir: dir, Name: fixture.id}, func() {}, nil
			}
			b.ReportAllocs()
			for b.Loop() {
				state := model.ReviewProgress{SessionID: session.ID, TotalSegments: len(segments)}
				if err := w.review.run(w.ctx, session, segments, &state); err != nil {
					b.Fatal(err)
				}
				if state.Stage != "completed" || state.CompletedSegments != len(segments) {
					b.Fatalf("recognition did not complete: %+v", state)
				}
			}
		})
	}
}

func auditReviewFixture(b *testing.B, pairs int, aac bool) (*Workspace, model.Session, []model.Segment) {
	b.Helper()
	if _, err := media.Tool("ffmpeg"); err != nil {
		b.Skip(err)
	}
	root := b.TempDir()
	w, err := OpenWorkspace(filepath.Join(root, "test data"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(w.Close)
	dir := filepath.Join(root, "音频's tests")
	if err := os.Mkdir(dir, 0700); err != nil {
		b.Fatal(err)
	}
	const stepMs = 220
	source := filepath.Join(dir, "原声.wav")
	durationMs := int64(pairs*stepMs + 100)
	auditWriteWAV(b, source, int(durationMs)*16, 0)
	if aac {
		encoded := filepath.Join(dir, "原声.m4a")
		if _, err := media.Run(w.ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", source,
			"-af", "aresample=48000", "-ac", "2", "-c:a", "aac", "-b:a", "96k", encoded); err != nil {
			b.Fatal(err)
		}
		source = encoded
	}
	session := model.Session{ID: uuid.NewString(), Title: "Audio audit", MediaType: "audio", MediaPath: source, DurationMs: durationMs, Status: "completed"}
	if _, err := w.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status) VALUES (?,?,?,?,?,?)`,
		session.ID, session.Title, session.MediaPath, session.MediaType, session.DurationMs, session.Status); err != nil {
		b.Fatal(err)
	}
	segments := make([]model.Segment, pairs)
	for i := range segments {
		target := filepath.Join(dir, fmt.Sprintf("译文-%02d.wav", i+1))
		auditWriteWAV(b, target, 2403+i*67, i+1)
		segment := model.Segment{
			ID: uuid.NewString(), SessionID: session.ID, SeqIndex: i + 1, TargetAudioPath: target,
			SourceStartMs: int64(i*stepMs + 20), SourceEndMs: int64(i*stepMs + 161 + i%11),
		}
		if _, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path) VALUES (?,?,?,?,?,?)`,
			segment.ID, segment.SessionID, segment.SeqIndex, segment.SourceStartMs, segment.SourceEndMs, segment.TargetAudioPath); err != nil {
			b.Fatal(err)
		}
		segments[i] = segment
	}
	return w, session, segments
}

func auditWriteWAV(b *testing.B, path string, samples, phase int) {
	b.Helper()
	header := reviewWAVHeader(uint32(samples * 2))
	data := make([]byte, len(header)+samples*2)
	copy(data, header[:])
	for i := range samples {
		value := int16(((i+phase)*53)%16000 - 8000)
		binary.LittleEndian.PutUint16(data[len(header)+i*2:], uint16(value))
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		b.Fatal(err)
	}
}
