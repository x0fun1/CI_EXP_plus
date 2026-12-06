package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

func TestReviewProgressThrottlePreservesLatestStateAndStageChanges(t *testing.T) {
	service := ReviewService{progress: make(map[string]model.ReviewProgress)}
	first := time.Unix(0, 0)
	for _, trial := range []struct {
		elapsed int
		stage   string
		percent int
		emit    bool
	}{
		{0, "merging_audio", 0, true}, {25, "merging_audio", 5, false}, {99, "merging_audio", 10, false},
		{100, "merging_audio", 19, true}, {101, "transcribing", 20, true}, {195, "transcribing", 89, false},
		{196, "completed", 100, true},
	} {
		state := model.ReviewProgress{SessionID: "fixture", Stage: trial.stage, Percent: trial.percent}
		if got := service.recordProgress(state, first.Add(time.Duration(trial.elapsed)*time.Millisecond)); got != trial.emit || service.progress[state.SessionID] != state {
			t.Fatalf("progress at %d ms not preserved or wrong emit decision %v: %+v", trial.elapsed, got, service.progress[state.SessionID])
		}
	}
}

func TestReviewStreamsCanonicalWAVWithoutFFmpeg(t *testing.T) {
	t.Setenv("PATH", "")
	if _, err := media.Tool("ffmpeg"); err == nil {
		t.Skip("FFmpeg is bundled beside this test binary and cannot be disabled with PATH")
	}
	w, session, segments, _, _ := writeAudioPropertyPractice(t, audioPropertyTimeline{{GapMs: 7, SourceMs: 17, TargetSamples: 93}})
	wave, err := w.review.mergeAudio(w.ctx, session, segments, func(int) {})
	if err != nil {
		t.Fatal(err)
	}
	defer wave.file.Close()
	if wave.samples != 17*16+93 {
		t.Fatalf("Go-only WAV merge produced %d samples", wave.samples)
	}
}

func TestResidentReviewReusesModelAndDropsCanceledProcess(t *testing.T) {
	w, id, _, _ := reviewFixture(t)
	const modelID = "test-model"
	if err := w.paths.SetActiveASRModel(modelID); err != nil {
		t.Fatal(err)
	}
	review := w.review
	var pins, loads, closes atomic.Int32
	var block atomic.Bool
	started := make(chan struct{})
	review.acquireModel = func() (model.ASRModelInfo, func(), error) {
		pins.Add(1)
		return model.ASRModelInfo{ID: modelID, ModelDir: "fixture"}, func() { pins.Add(-1) }, nil
	}
	review.newEngine = func(lifetime context.Context, _ string) (ASREngine, error) {
		if lifetime != w.ctx {
			t.Error("native process lifetime is a review request rather than the workspace")
		}
		return testReviewEngine{
			load: func(context.Context, string) error { loads.Add(1); return nil },
			transcribe: func(ctx context.Context, _ reviewClip) (string, error) {
				if block.Load() {
					close(started)
					<-ctx.Done()
					return "", ctx.Err()
				}
				return "fixture", nil
			},
			close: func() {
				if pins.Load() == 0 {
					t.Error("native process closed after releasing its weight lease")
				}
				closes.Add(1)
			},
		}, nil
	}
	start := func() {
		t.Helper()
		if err := review.ProcessSessionForReview(id); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		start()
		waitReview(t, review, id)
		if state, err := review.GetReviewProgress(id); err != nil || state.Stage != "completed" || loads.Load() != 1 || closes.Load() != 0 || pins.Load() != 1 {
			t.Fatalf("completed review did not retain exactly one loaded lease: %+v, %v; loads=%d closes=%d pins=%d", state, err, loads.Load(), closes.Load(), pins.Load())
		}
	}
	review.retireInactiveModel("stale-event-model")
	if closes.Load() != 0 {
		t.Fatal("a stale activation notice evicted the current model")
	}
	block.Store(true)
	start()
	waitReviewSignal(t, started, "warm engine to accept a request")
	review.evictIdleModel(modelID)
	if closes.Load() != 0 || pins.Load() != 1 {
		t.Fatal("eviction disrupted a busy process")
	}
	canceled := make(chan struct{})
	go func() { _ = review.CancelReviewProcessing(); close(canceled) }()
	waitReviewSignal(t, canceled, "canceled warm process to close")
	if closes.Load() != 1 || pins.Load() != 0 {
		t.Fatal("review cancellation returned with a poisoned warm engine or pin")
	}
	block.Store(false)
	start()
	waitReview(t, review, id)
	if loads.Load() != 2 || pins.Load() != 1 {
		t.Fatal("the next review did not load a fresh process")
	}
	review.evictIdleModel(modelID)
	if closes.Load() != 2 || pins.Load() != 0 {
		t.Fatal("idle eviction did not synchronously close and release")
	}
}

func TestReviewLegacyCompressedRecordingUsesExactDecodedSamples(t *testing.T) {
	input := audioPropertyTimeline{{SourceMs: 27, TargetSamples: 3200}, {GapMs: 20, SourceMs: 31, TargetSamples: 717}}
	w, session, segments, source, targets := writeAudioPropertyPractice(t, input)
	if _, err := media.Tool("ffmpeg"); err != nil {
		t.Skip(err)
	}
	legacy := filepath.Join(w.root, "旧译文 48k.mp3")
	if _, err := media.Run(w.ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", segments[0].TargetAudioPath,
		"-ar", "48000", "-ac", "2", "-c:a", "libmp3lame", legacy); err != nil {
		t.Fatal(err)
	}
	// Compare with FFmpeg's former standalone conversion, independent of DecodePCM.
	normalized := filepath.Join(w.root, "expected.wav")
	if _, err := media.Run(w.ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", legacy,
		"-map", "0:a:0", "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", normalized); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(normalized)
	if err != nil {
		t.Fatal(err)
	}
	targets[0], err = media.WAVPCM(raw)
	if err != nil {
		t.Fatal(err)
	}
	segments[0].TargetAudioPath = legacy
	wave, err := w.review.mergeAudio(w.ctx, session, segments, func(int) {})
	if err != nil {
		t.Fatal(err)
	}
	defer wave.file.Close()
	var want []byte
	for i, segment := range segments {
		want = append(want, source[segment.SourceStartMs*32:segment.SourceEndMs*32]...)
		want = append(want, targets[i]...)
	}
	got, err := io.ReadAll(io.NewSectionReader(wave.file, wave.dataOffset, wave.samples*2))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("legacy recording changed the expected interleaving (%d vs %d bytes): %v", len(got), len(want), err)
	}
}

// Unlike the download acceptance test, this opt-in fixture reuses installed
// models. It checks real speech on the optimized AAC and warmed ASR paths.
func TestAuditAACReviewWithInstalledModels(t *testing.T) {
	samples := os.Getenv("CI_TRAINER_AUDIT_ASR_SAMPLES")
	if samples == "" {
		t.Skip("set CI_TRAINER_AUDIT_ASR_SAMPLES to the official SenseVoice test_wavs directory")
	}
	models := map[string]string{
		senseVoiceID: os.Getenv("CI_TRAINER_AUDIT_SENSEVOICE_DIR"),
		youdaoID:     os.Getenv("CI_TRAINER_AUDIT_YOUDAO_DIR"),
	}
	w := testWorkspace(t, filepath.Join(t.TempDir(), "语音复盘"))
	original := filepath.Join(w.root, "真实 AAC 原声.m4a")
	if _, err := media.Run(w.ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", filepath.Join(samples, "zh.wav"),
		"-c:a", "aac", "-ac", "2", "-ar", "48000", original); err != nil {
		t.Fatal(err)
	}
	target, err := os.ReadFile(filepath.Join(samples, "en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	session, err := NewSessionService(w).CreateSession(original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewSegmentService(w).SaveRecording(session.ID, 0, session.DurationMs, base64.StdEncoding.EncodeToString(target)); err != nil {
		t.Fatal(err)
	}
	w.review.acquireModel = func() (model.ASRModelInfo, func(), error) {
		id := w.paths.ActiveASRModel()
		return model.ASRModelInfo{ID: id, ModelDir: models[id], Name: id}, func() {}, nil
	}
	for _, id := range []string{senseVoiceID, youdaoID} {
		t.Run(id, func(t *testing.T) {
			if models[id] == "" {
				t.Skip("no installed model directory supplied")
			}
			if err := w.paths.SetActiveASRModel(id); err != nil {
				t.Fatal(err)
			}
			w.review.retireInactiveModel(id)
			var resident *residentASR
			for range 2 {
				if err := w.review.ProcessSessionForReview(session.ID); err != nil {
					t.Fatal(err)
				}
				waitReview(t, w.review, session.ID)
				state, err := w.review.GetReviewProgress(session.ID)
				if err != nil || state.Stage != "completed" || state.ModelID != id {
					t.Fatalf("real review did not complete: %+v, %v", state, err)
				}
				segments, err := db.Segments(w.ctx, w.db, session.ID)
				if err != nil || len(segments) != 1 || !strings.Contains(segments[0].SourceText, "早上") || !strings.Contains(strings.ToLower(segments[0].TargetText), "chief") {
					t.Fatalf("real AAC and translated WAV were not recognized as separate spans: %+v, %v", segments, err)
				}
				if resident != nil && w.review.resident != resident {
					t.Fatal("reanalysis restarted the real native process")
				}
				resident = w.review.resident
				if resident == nil {
					t.Fatal("the completed review did not leave a resident process")
				}
			}
		})
	}
}
