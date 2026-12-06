package service

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

type reviewInput struct {
	samples int
	value   int16
}

type testReviewEngine struct {
	load       func(context.Context, string) error
	transcribe func(context.Context, reviewClip) (string, error)
	close      func()
}

func (e testReviewEngine) Load(ctx context.Context, dir string) error {
	if e.load != nil {
		return e.load(ctx, dir)
	}
	return nil
}
func (e testReviewEngine) Transcribe(ctx context.Context, clip reviewClip) (string, error) {
	return e.transcribe(ctx, clip)
}
func (e testReviewEngine) Close() error {
	if e.close != nil {
		e.close()
	}
	return nil
}

func TestReviewPipelineUsesExactInterleavedAudioAndReusesCache(t *testing.T) {
	w, sessionID, inputs, inputPaths := reviewFixture(t)
	review := w.review
	state, err := review.GetReviewProgress(sessionID)
	if err != nil || state.Stage != "idle" || state.MergedAudioPath != "" {
		t.Fatalf("legacy review starts before its merge: %+v, %v", state, err)
	}
	review.acquireModel = func() (model.ASRModelInfo, func(), error) { return model.ASRModelInfo{}, nil, errNoActiveASRModel }
	if err := review.ProcessSessionForReview(sessionID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, review, sessionID)
	state, err = review.GetReviewProgress(sessionID)
	if err != nil || state.Stage != "awaiting_model" || state.MergedAudioPath != w.mergedReviewPath(sessionID) || state.CompletedSegments != 0 {
		t.Fatalf("merge without installed model: %+v, %v", state, err)
	}
	wave, err := openReviewWave(state.MergedAudioPath)
	if err != nil {
		t.Fatal(err)
	}
	var start int64
	for i, want := range inputs {
		end := start + int64(want.samples)
		out := filepath.Join(t.TempDir(), fmt.Sprintf("part-%d.wav", i))
		if err := wave.cut(w.ctx, out, start, end); err != nil {
			wave.file.Close()
			t.Fatal(err)
		}
		if err := checkReviewSamples(out, want); err != nil {
			wave.file.Close()
			t.Fatalf("merged audio part %d: %v", i+1, err)
		}
		start = end
	}
	if err := wave.file.Close(); err != nil {
		t.Fatal(err)
	}
	segments, err := db.Segments(w.ctx, w.db, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	first, second := segments[0], segments[1]
	if first.MergedSourceEndSample != 1136 || first.MergedTargetEndSample != 3109 ||
		second.MergedSourceEndSample != 4549 || second.MergedTargetEndSample != 5432 ||
		first.MergedSourceStartMs != 0 || first.MergedSourceEndMs != 71 || first.MergedTargetStartMs != 71 || first.MergedTargetEndMs != 194 ||
		second.MergedSourceStartMs != 194 || second.MergedSourceEndMs != 284 || second.MergedTargetStartMs != 284 || second.MergedTargetEndMs != 340 {
		t.Fatalf("unexpected stored interleaved offsets: %+v", segments)
	}
	if first.SourceText != "old source 1" || first.TargetText != "old target 1" || first.AIFeedbackJSON == "" {
		t.Fatalf("merge alone replaced legacy history: %+v", first)
	}
	// Reanalysis can only succeed now by cutting the existing fusion.
	for _, path := range inputPaths {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	review.acquireModel = readyTestReviewModel
	replies := []string{"new source 1", "new target 1", "old source 2", "old target 2"}
	var calls int
	review.newEngine = func(_ context.Context, id string) (ASREngine, error) {
		if id != "test-model" {
			return nil, fmt.Errorf("unexpected selected model %s", id)
		}
		return testReviewEngine{transcribe: func(_ context.Context, clip reviewClip) (string, error) {
			if calls >= len(inputs) {
				return "", errors.New("extra recognition request")
			}
			if err := checkReviewClip(clip, inputs[calls]); err != nil {
				return "", err
			}
			text := replies[calls]
			calls++
			return text, nil
		}}, nil
	}
	if err := review.ProcessSessionForReview(sessionID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, review, sessionID)
	state, err = NewReviewService(w).GetReviewProgress(sessionID)
	if err != nil || state.Stage != "completed" || state.ModelID != "test-model" || state.ModelName != "Fixture Model" || state.CompletedSegments != 2 || state.Percent != 100 || calls != 4 {
		t.Fatalf("review status did not persist, calls=%d, progress=%+v, err=%v", calls, state, err)
	}
	segments, err = db.Segments(w.ctx, w.db, sessionID)
	if err != nil || segments[0].SourceText != "new source 1" || segments[0].TargetText != "new target 1" || segments[0].AIFeedbackJSON != "" || segments[1].AIFeedbackJSON == "" {
		t.Fatalf("only changed and successful texts should replace existing data: %+v, %v", segments, err)
	}
	var failedCalls int
	review.newEngine = func(context.Context, string) (ASREngine, error) {
		return testReviewEngine{transcribe: func(context.Context, reviewClip) (string, error) {
			failedCalls++
			if failedCalls == 2 {
				return "", errors.New("fixture failed on target")
			}
			return "unfinished replacement of source 1", nil
		}}, nil
	}
	if err := review.ProcessSessionForReview(sessionID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, review, sessionID)
	state, err = review.GetReviewProgress(sessionID)
	if err != nil || state.Stage != "error" || !strings.Contains(state.ErrorMsg, "片段 1 译文") || state.CompletedSegments != 0 {
		t.Fatalf("failed rerun revision should report exact clip: %+v, %v", state, err)
	}
	previous, err := db.Segment(w.ctx, w.db, first.ID)
	if err != nil || previous.SourceText != "new source 1" || previous.TargetText != "new target 1" {
		t.Fatalf("failed rerun overwrote prior transcription: %+v, %v", previous, err)
	}
}

func TestCancelReviewWaitsForEngineReleaseAndKeepsMerge(t *testing.T) {
	w, sessionID, _, _ := reviewFixture(t)
	review := w.review
	review.acquireModel = readyTestReviewModel
	started := make(chan struct{})
	closing := make(chan struct{})
	canClose := make(chan struct{})
	var unlock sync.Once
	t.Cleanup(func() { unlock.Do(func() { close(canClose) }) })
	review.newEngine = func(context.Context, string) (ASREngine, error) {
		return testReviewEngine{
			transcribe: func(ctx context.Context, _ reviewClip) (string, error) {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			},
			close: func() {
				close(closing)
				<-canClose
			},
		}, nil
	}
	if err := review.ProcessSessionForReview(sessionID); err != nil {
		t.Fatal(err)
	}
	waitReviewSignal(t, started, "transcription to start")
	if err := review.ProcessSessionForReview(sessionID); err != nil {
		t.Fatalf("duplicate process call should be idempotent: %v", err)
	}
	cancelled := make(chan struct{})
	go func() {
		_ = review.CancelReviewProcessing()
		close(cancelled)
	}()
	waitReviewSignal(t, closing, "engine to begin closing")
	select {
	case <-cancelled:
		t.Fatal("cancel returned before the model released its resources")
	default:
	}
	unlock.Do(func() { close(canClose) })
	waitReviewSignal(t, cancelled, "review cancellation")
	state, err := review.GetReviewProgress(sessionID)
	if err != nil || state.Stage != "canceled" || state.MergedAudioPath == "" || state.CompletedSegments != 0 {
		t.Fatalf("cancellation lost cached audio or claimed recognition: %+v, %v", state, err)
	}
}

func readyTestReviewModel() (model.ASRModelInfo, func(), error) {
	return model.ASRModelInfo{ID: "test-model", Name: "Fixture Model", ModelDir: "fixture"}, func() {}, nil
}

func reviewFixture(t *testing.T) (*Workspace, string, []reviewInput, []string) {
	t.Helper()
	if _, err := media.Tool("ffmpeg"); err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	practiceDir := filepath.Join(root, "音频's files")
	if err := os.MkdirAll(practiceDir, 0700); err != nil {
		t.Fatal(err)
	}
	w := testWorkspace(t, root)
	source := filepath.Join(practiceDir, "source.wav")
	first := filepath.Join(practiceDir, "译文1.wav")
	second := filepath.Join(practiceDir, "译文2.wav")
	inputs := []reviewInput{{1136, 1000}, {1973, 2000}, {1440, 3000}, {883, -4000}}
	writeReviewFixture(t, source, []reviewInput{{320, -2200}, inputs[0], {464, -2200}, inputs[2], {480, -2200}})
	writeReviewFixture(t, first, inputs[1:2])
	writeReviewFixture(t, second, inputs[3:4])
	id := uuid.NewString()
	if _, err := w.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status) VALUES (?,'Review',?,'audio',240,'completed')`, id, source); err != nil {
		t.Fatal(err)
	}
	for i, recording := range []string{first, second} {
		text := fmt.Sprint(i + 1)
		if _, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path,asr_status,source_text,target_text,ai_feedback_json)
			VALUES (?,?,?,?,?,?,'done',?,?,'{"score": 77}')`, uuid.NewString(), id, i+1, []int64{20, 120}[i], []int64{91, 210}[i], recording, "old source "+text, "old target "+text); err != nil {
			t.Fatal(err)
		}
	}
	return w, id, inputs, []string{source, first, second}
}

func writeReviewFixture(t *testing.T, path string, spans []reviewInput) {
	t.Helper()
	var data []byte
	for _, span := range spans {
		for range span.samples {
			data = binary.LittleEndian.AppendUint16(data, uint16(span.value))
		}
	}
	header := reviewWAVHeader(uint32(len(data)))
	if err := os.WriteFile(path, append(header[:], data...), 0600); err != nil {
		t.Fatal(err)
	}
}

func reviewWAVHeader(dataBytes uint32) [44]byte { return media.WAVHeader(dataBytes) }

// Serialize a test clip so the property suite can also exercise WAV round trips.
func (wave *reviewWave) cut(ctx context.Context, path string, start, end int64) error {
	clip, err := wave.clip(start, end)
	if err != nil {
		return err
	}
	output, err := os.Create(path)
	if err != nil {
		return err
	}
	length := clip.pcm.Size()
	header := media.WAVHeader(uint32(length))
	_, err = output.Write(header[:])
	if err == nil {
		err = copyReviewBytes(ctx, output, clip.pcm, length, make([]byte, 32<<10))
	}
	return errors.Join(err, output.Close())
}

func checkReviewSamples(path string, want reviewInput) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	pcm, err := media.WAVPCM(data)
	if err != nil {
		return err
	}
	return checkReviewPCM(pcm, want)
}

func checkReviewClip(clip reviewClip, want reviewInput) error {
	if clip.span.Samples != int64(want.samples) {
		return fmt.Errorf("clip has %d samples, want %d", clip.span.Samples, want.samples)
	}
	pcm := make([]byte, clip.pcm.Size())
	if _, err := clip.pcm.ReadAt(pcm, 0); err != nil {
		return err
	}
	return checkReviewPCM(pcm, want)
}

func checkReviewPCM(pcm []byte, want reviewInput) error {
	if len(pcm)/2 != want.samples {
		return fmt.Errorf("got %d samples, want %d", len(pcm)/2, want.samples)
	}
	for i := 0; i < len(pcm); i += 2 {
		if value := int16(binary.LittleEndian.Uint16(pcm[i:])); value != want.value {
			return fmt.Errorf("sample %d is %d, want %d", i/2, value, want.value)
		}
	}
	return nil
}

func waitReview(t *testing.T, service *ReviewService, id string) {
	t.Helper()
	service.mu.Lock()
	job := service.job
	service.mu.Unlock()
	if job != nil && job.sessionID == id {
		waitReviewSignal(t, job.done, "review processing")
	}
}

func waitReviewSignal(t *testing.T, done <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}
