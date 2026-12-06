package service

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ci-trainer/internal/asr"
)

func TestMain(m *testing.M) {
	// Like the desktop executable, the test executable can host the real
	// SenseVoice worker when it is invoked as a child process.
	if len(os.Args) > 1 && os.Args[1] == asr.WorkerFlag {
		if err := asr.RunNative(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// The opt-in run downloads both production models and checks real inference.
// Point CI_TRAINER_ASR_TEST_SAMPLES at the official SenseVoice test_wavs directory.
func TestLiveASRReview(t *testing.T) {
	samples := os.Getenv("CI_TRAINER_ASR_TEST_SAMPLES")
	if samples == "" {
		t.Skip("set CI_TRAINER_ASR_TEST_SAMPLES to exercise the two production ASR downloads and engines")
	}
	if packages := asrPackages(); packages[1].Unsupported != "" {
		t.Skip(packages[1].Unsupported)
	}
	source, err := filepath.Abs(filepath.Join(samples, "zh.wav"))
	if err != nil {
		t.Fatal(err)
	}
	target, err := os.ReadFile(filepath.Join(samples, "en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := OpenWorkspace(filepath.Join(t.TempDir(), "语音复盘"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	installLiveASRModel(t, w.models, senseVoiceID, "default")
	sessions, segments := NewSessionService(w), NewSegmentService(w)
	session, err := sessions.CreateSession(source)
	if err != nil {
		t.Fatal(err)
	}
	segment, err := segments.SaveRecording(session.ID, 0, session.DurationMs, base64.StdEncoding.EncodeToString(target))
	if err != nil || segment.ASRStatus != "pending" || segment.SourceText != "" || segment.TargetText != "" {
		t.Fatalf("recording should save pending: %+v: %v", segment, err)
	}
	if _, err := sessions.FinishSession(session.ID); err != nil {
		t.Fatal(err)
	}
	if progress, err := w.review.GetReviewProgress(session.ID); err != nil || progress.Stage != "idle" {
		t.Fatalf("review must wait to be started explicitly: %+v: %v", progress, err)
	}
	checkReview := func(modelID string) string {
		t.Helper()
		if err := w.review.ProcessSessionForReview(session.ID); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Minute)
		for time.Now().Before(deadline) {
			progress, err := w.review.GetReviewProgress(session.ID)
			if err != nil || progress.Stage == "error" || progress.Stage == "awaiting_model" || progress.Stage == "canceled" {
				t.Fatalf("review with %s failed: %+v: %v", modelID, progress, err)
			}
			if progress.Stage == "completed" && progress.ModelID == modelID {
				got, err := segments.ListSegments(session.ID)
				if err != nil || len(got) != 1 {
					t.Fatalf("failed to load recognized segment: %v", err)
				}
				text := got[0]
				if text.ASRStatus != "done" || !strings.Contains(text.SourceText, "早上") || !strings.Contains(strings.ToLower(text.TargetText), "chief") {
					t.Fatalf("%s did not recognize the correct speech in each cut: %q / %q", modelID, text.SourceText, text.TargetText)
				}
				t.Logf("%s recognized Chinese source and English interpretation separately", modelID)
				return progress.MergedAudioPath
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("review with %s timed out", modelID)
		return ""
	}
	merged := checkReview(senseVoiceID)
	before, err := os.Stat(merged)
	if err != nil {
		t.Fatal(err)
	}
	sourceName := os.Getenv("CI_TRAINER_ASR_TEST_YOUDAO_SOURCE")
	if sourceName == "" {
		sourceName = "default"
	}
	youdao := installLiveASRModel(t, w.models, youdaoID, sourceName)
	if rerun := checkReview(youdaoID); rerun != merged {
		t.Fatalf("rerun used a different merged file: %q", rerun)
	}
	after, err := os.Stat(merged)
	if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("rerun rewrote the cached merge: %v", err)
	}
	exporter := NewExportService(w)
	finished, cuts, err := exporter.material(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "原译融合.wav")
	if err := exporter.writeMergedAudio(output, finished, cuts); err != nil {
		t.Fatal(err)
	}
	exported, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := os.ReadFile(merged)
	if err != nil || !bytes.Equal(cache, exported) {
		t.Fatalf("export did not copy the cached WAV verbatim: %v", err)
	}
	if err := w.models.SetActiveASRModel(senseVoiceID); err != nil {
		t.Fatal(err)
	}
	if err := w.models.DeleteASRModel(youdaoID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(youdao); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted model still occupies its installation directory: %v", err)
	}
}

func installLiveASRModel(t *testing.T, manager *ASRModelManager, modelID, source string) string {
	t.Helper()
	if err := manager.DownloadAndEnableASRModel(modelID, source); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Minute)
	for time.Now().Before(deadline) {
		models, err := manager.ListASRModels()
		if err != nil {
			t.Fatal(err)
		}
		for _, model := range models {
			if model.ID == modelID {
				switch model.Status {
				case "ready":
					if !model.IsActive {
						t.Fatalf("%s downloaded but did not auto-activate", modelID)
					}
					t.Logf("%s installed and enabled from %s", modelID, source)
					return model.ModelDir
				case "error":
					t.Fatalf("install %s: %s", modelID, model.ErrorMsg)
				}
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("install %s timed out", modelID)
	return ""
}
