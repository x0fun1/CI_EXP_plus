package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

func simRecording(ms int, value int16) string {
	pcm := bytes.Repeat(binary.LittleEndian.AppendUint16(nil, uint16(value)), ms*16)
	header := media.WAVHeader(uint32(len(pcm)))
	return base64.StdEncoding.EncodeToString(append(header[:], pcm...))
}

func TestPracticeModesProtectHistoryAndCues(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	material := restartTestMaterial(t, w)
	studio, recorder := NewSessionService(w), NewSegmentService(w)
	draft, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil || draft.PracticeMode != model.Consecutive {
		t.Fatalf("default draft = %+v, %v", draft, err)
	}
	if _, err := recorder.SetCuePoints(draft.ID, []int64{250, 1500}); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.SetDraftPracticeMode(draft.ID, "unknown"); err == nil {
		t.Fatal("accepted unknown mode")
	}
	session, err := studio.SetDraftPracticeMode(draft.ID, model.Simultaneous)
	if err != nil || session.ID != draft.ID || session.PracticeMode != model.Simultaneous {
		t.Fatalf("switch = %+v, %v", session, err)
	}
	if _, err := recorder.SetCuePoints(session.ID, nil); err == nil {
		t.Fatal("simultaneous session cleared shared cues")
	}
	data := simRecording(1000, 1500)
	if _, err := recorder.SaveRecording(session.ID, 0, 1000, data); err == nil {
		t.Fatal("saved an alternating recording into a simultaneous session")
	}
	first, err := recorder.SaveSimultaneousRecording(session.ID, 100, 1100, data)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := recorder.SaveSimultaneousRecording(session.ID, 100, 1100, data); err != nil || duplicate.ID != first.ID {
		t.Fatalf("retry returned %+v, %v", duplicate, err)
	}
	if _, err := studio.SetDraftPracticeMode(session.ID, model.Consecutive); err == nil {
		t.Fatal("switched a session after capture")
	}
	for _, interval := range [][2]int64{{0, 600}, {1200, 2200}, {1100, 1800}, {1100, 2400}, {1100, 3001}} {
		if _, err := recorder.SaveSimultaneousRecording(session.ID, interval[0], interval[1], data); err == nil {
			t.Fatalf("accepted overlap, gap, or misaligned recording at %v", interval)
		}
	}
	if _, err := recorder.SaveSimultaneousRecording(session.ID, 1100, 2100, data); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.FinishSession(session.ID); err != nil {
		t.Fatal(err)
	}
	repeat, err := studio.RestartPractice(session.ID)
	if err != nil || repeat.PracticeMode != model.Simultaneous || repeat.ID == session.ID {
		t.Fatalf("repeat = %+v, %v", repeat, err)
	}
	other, err := studio.RestartPracticeInMode(session.ID, model.Consecutive)
	if err != nil || other.PracticeMode != model.Consecutive {
		t.Fatalf("switch on repeat = %+v, %v", other, err)
	}
	assertRestartCues(t, recorder, other.ID, []int64{250, 1500})
	history, err := studio.ListSessions()
	if err != nil || len(history) != 3 || !slices.ContainsFunc(history, func(row model.SessionSummary) bool {
		return row.ID == session.ID && row.PracticeMode == model.Simultaneous && row.SegmentCount == 2 && row.Status == "completed"
	}) {
		t.Fatalf("history = %+v, %v", history, err)
	}
}

func TestSimultaneousTracksExportPlaybackAndSeparateASR(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	if err := w.StartMedia(); err != nil {
		t.Fatal(err)
	}
	material := restartTestMaterial(t, w)
	// Start 100 ms in, pause after 1200 ms, then finish with 500 ms of extra speech.
	writeReviewFixture(t, material.MediaPath, []reviewInput{{1600, 87}, {19200, 1100}, {27200, -1500}})
	session, err := NewSessionService(w).CreateSessionFromMaterialInMode(material.ID, model.Simultaneous)
	if err != nil {
		t.Fatal(err)
	}
	recorder := NewSegmentService(w)
	if _, err := recorder.SaveSimultaneousRecording(session.ID, 100, 1300, simRecording(1200, -2222)); err != nil {
		t.Fatal(err)
	}
	if _, err := recorder.SaveSimultaneousRecording(session.ID, 1300, 3000, simRecording(2200, 3100)); err != nil {
		t.Fatal(err)
	}
	if err := w.review.ProcessSessionForReview(session.ID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, session.ID)
	state, err := w.review.GetReviewProgress(session.ID)
	if err != nil || state.Stage != "awaiting_model" || state.MergedAudioPath == "" {
		t.Fatalf("review must be playable without ASR: %+v, %v", state, err)
	}
	// The mono cache must suffice for streaming, exports and re-recognition.
	if err := os.Remove(material.MediaPath); err != nil {
		t.Fatal(err)
	}
	exporter := NewExportService(w)
	parent := t.TempDir()
	if _, err := exporter.writeSimultaneousAudio(session.ID, w.root, "split"); err == nil {
		t.Fatal("exported inside managed workspace")
	}
	pair, err := exporter.writeSimultaneousAudio(session.ID, parent, "split")
	if err != nil {
		t.Fatal(err)
	}
	another, err := exporter.writeSimultaneousAudio(session.ID, parent, "split")
	if err != nil || pair == another {
		t.Fatalf("duplicate split destination = %q, %v", another, err)
	}
	stereo, err := exporter.writeSimultaneousAudio(session.ID, filepath.Join(parent, "双声道.wav"), "stereo")
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	both, left, right := read(stereo), read(filepath.Join(pair, "原文.wav")), read(filepath.Join(pair, "译文.wav"))
	for kind, data := range map[string][]byte{"source": left, "target": right, "stereo": both} {
		channels := 1
		if kind == "stereo" {
			channels = 2
		}
		if len(data) != 44+3400*32*channels || int(binary.LittleEndian.Uint16(data[22:])) != channels ||
			int(binary.LittleEndian.Uint32(data[28:])) != 32000*channels || int(binary.LittleEndian.Uint16(data[32:])) != 2*channels ||
			int(binary.LittleEndian.Uint32(data[40:])) != len(data)-44 {
			t.Fatalf("%s has incorrect WAV metadata", kind)
		}
		url, err := w.review.SimultaneousURL(session.ID, kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, start := range []int{0, 29, 43, 45, 44 + 1200*32*channels - 3, len(data) - 7} {
			end := min(start+137, len(data)-1)
			req, err := http.NewRequest(http.MethodGet, url, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			got, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 206 || readErr != nil || !bytes.Equal(got, data[start:end+1]) {
				t.Fatalf("%s seek at byte %d failed: %s, %v", kind, start, resp.Status, readErr)
			}
		}
	}
	sample := func(data []byte, n int) int16 { return int16(binary.LittleEndian.Uint16(data[44+n*2:])) }
	for i := range 3400 * 16 {
		l, r := int16(1100), int16(-2222)
		if i >= 1200*16 {
			l, r = -1500, 3100
		}
		if i >= 2900*16 {
			l = 0
		}
		if sample(both, 2*i) != l || sample(both, 2*i+1) != r || sample(left, i) != l || sample(right, i) != r {
			t.Fatalf("channels shifted or mixed at frame %d", i)
		}
	}
	inputs := []reviewInput{{19200, 1100}, {19200, -2222}, {27200, -1500}, {35200, 3100}}
	var calls int
	w.review.acquireModel = readyTestReviewModel
	w.review.newEngine = func(context.Context, string) (ASREngine, error) {
		return testReviewEngine{transcribe: func(_ context.Context, clip reviewClip) (string, error) {
			if calls >= len(inputs) {
				return "", errors.New("too many clips")
			}
			if err := checkReviewClip(clip, inputs[calls]); err != nil {
				return "", err
			}
			calls++
			return fmt.Sprint(calls), nil
		}}, nil
	}
	if err := w.review.ProcessSessionForReview(session.ID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, session.ID)
	rows, err := recorder.ListSegments(session.ID)
	if err != nil || len(rows) != 2 || calls != 4 || rows[0].SourceText != "1" || rows[0].TargetText != "2" || rows[1].SourceText != "3" || rows[1].TargetText != "4" {
		t.Fatalf("incorrect ASR pairing: %+v (%d calls), %v", rows, calls, err)
	}
	if !strings.Contains(markdownReport(session, rows), "同传复盘") {
		t.Fatal("wrong report mode")
	}
}

// Run with the official SenseVoice model directory, including test_wavs.
func TestSimultaneousLiveVideoASR(t *testing.T) {
	dir := os.Getenv("CI_TRAINER_AUDIT_SENSEVOICE_DIR")
	if dir == "" {
		t.Skip("set CI_TRAINER_AUDIT_SENSEVOICE_DIR to run local bilingual video inference")
	}
	w := testWorkspace(t, t.TempDir())
	video := filepath.Join(t.TempDir(), "原文视频.mp4")
	if _, err := media.Run(w.ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:r=10:d=5.6", "-i", filepath.Join(dir, "test_wavs", "zh.wav"),
		"-map", "0:v:0", "-map", "1:a:0", "-c:v", "mpeg4", "-c:a", "aac", video); err != nil {
		t.Fatal(err)
	}
	session, err := NewSessionService(w).CreateSessionInMode(video, model.Simultaneous)
	if err != nil || session.MediaType != "video" {
		t.Fatalf("video import: %+v, %v", session, err)
	}
	target, err := os.ReadFile(filepath.Join(dir, "test_wavs", "en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	recorder := NewSegmentService(w)
	if _, err := recorder.SaveSimultaneousRecording(session.ID, 0, session.DurationMs, base64.StdEncoding.EncodeToString(target)); err != nil {
		t.Fatal(err)
	}
	w.review.acquireModel = func() (model.ASRModelInfo, func(), error) {
		return model.ASRModelInfo{ID: senseVoiceID, Name: "SenseVoice", ModelDir: dir}, func() {}, nil
	}
	if err := w.review.ProcessSessionForReview(session.ID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, session.ID)
	progress, err := w.review.GetReviewProgress(session.ID)
	if err != nil || progress.Stage != "completed" {
		t.Fatalf("recognition %+v, %v", progress, err)
	}
	rows, err := recorder.ListSegments(session.ID)
	if err != nil || len(rows) != 1 || !strings.Contains(rows[0].SourceText, "早上") || !strings.Contains(strings.ToLower(rows[0].TargetText), "chief") {
		t.Fatalf("expected a Chinese original and an English interpretation: %+v, %v", rows, err)
	}
	out, err := NewExportService(w).writeSimultaneousAudio(session.ID, filepath.Join(t.TempDir(), "stereo.wav"), "stereo")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := media.Run(w.ctx, "ffprobe", "-v", "error", "-show_entries", "stream=channels,duration", "-of", "default=nw=1", out)
	if err != nil || !strings.Contains(string(probe), "channels=2") || !strings.Contains(string(probe), "duration=7.152") {
		t.Fatalf("stereo probe: %s, %v", probe, err)
	}
	t.Logf("Chinese video and English microphone sample recognized independently. Export: %s", probe)
}
