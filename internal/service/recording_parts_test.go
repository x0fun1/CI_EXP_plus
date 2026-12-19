package service

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

func TestLongTakeSurvivesRestartAndRetries(t *testing.T) {
	root := t.TempDir()
	w, err := OpenWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if w != nil {
			w.Close()
		}
	}()
	session, err := NewSessionService(w).CreateSessionFromMaterial(restartTestMaterial(t, w).ID)
	if err != nil {
		t.Fatal(err)
	}
	service := NewSegmentService(w)
	id := uuid.NewString()
	// 105 x 20 s at 256 kbps exceeds 64 MiB even after MP3 encoding.
	const parts = 105
	a, b := simRecording(20000, 1001), simRecording(20000, -99)
	for i := 1; i <= parts; i++ {
		chunk := a
		if i%2 == 0 {
			chunk = b
		}
		if err := service.AppendRecordingPart(session.ID, id, 0, 3000, i, chunk); err != nil {
			t.Fatal(i, err)
		}
		if i == 1 {
			if err := service.AppendRecordingPart(session.ID, id, 0, 3000, 1, a); err != nil {
				t.Fatal(err)
			}
			if err := service.AppendRecordingPart(session.ID, id, 0, 3000, 1, b); err == nil {
				t.Fatal("accepted changed retry")
			}
			if err := service.AppendRecordingPart(session.ID, id, 0, 3000, 3, b); err == nil {
				t.Fatal("accepted missing part")
			}
			if _, err := service.SaveRecording(session.ID, 0, 3000, b); err == nil {
				t.Fatal("replaced partial recording")
			}
		}
	}
	if segments, err := service.ListSegments(session.ID); err != nil || len(segments) != 0 {
		t.Fatalf("draft exposed: %v %v", segments, err)
	}
	path := service.partPath(session.ID, id, parts)
	w.Close()
	w = nil
	service = NewSegmentService(testWorkspace(t, root))
	draft, err := service.GetRecordingDraft(session.ID)
	if err != nil || draft == nil || draft.ID != id || draft.Parts != parts || draft.Samples != parts*20*media.CaptureRate {
		t.Fatalf("draft %+v %v", draft, err)
	}
	if _, err := service.FinishRecordingParts(session.ID, id, parts-1); err == nil {
		t.Fatal("accepted incomplete part count")
	}
	seg, err := service.FinishRecordingParts(session.ID, id, parts)
	if err != nil || seg.TargetDurationMs != parts*20000 || seg.SeqIndex != 1 || seg.ID != id {
		t.Fatalf("finalize %+v, %v", seg, err)
	}
	if again, err := service.FinishRecordingParts(session.ID, id, parts); err != nil || again.ID != id {
		t.Fatalf("retry: %+v %v", again, err)
	}
	if err := service.DiscardRecordingParts(session.ID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("leftover checkpoint: %v", err)
	}
	if info, err := os.Stat(seg.TargetAudioPath); err != nil || info.Size() <= maxRecordingBytes {
		t.Fatalf("MP3 size: %v %v", info, err)
	}
	assertMP3(t, service.w, seg.TargetAudioPath)
	cache := mp3ReviewReader{ctx: service.w.ctx, path: seg.TargetAudioPath, samples: parts * 20 * media.PCMRate}
	for _, offset := range []int64{60, 1800, 2040} {
		var block [6400]byte
		if _, err := cache.ReadAt(block[:], offset*32000-3200); err != nil {
			t.Fatal(err)
		}
		for _, pos := range []int{1600, 4800} {
			want := 1001
			if (offset/20)%2 == 1 {
				want = -99
			}
			if pos < 3200 {
				want = 902 - want
			}
			if diff := int(int16(binary.LittleEndian.Uint16(block[pos:]))) - want; diff > 120 || diff < -120 {
				t.Fatalf("seek at %ds, byte %d: difference %d", offset, pos, diff)
			}
		}
	}
	// Decode sequentially. Check every window and ensure no encoder padding
	// accumulates even across 104 boundaries.
	err = media.DecodePCM(service.w.ctx, seg.TargetAudioPath, nil, func(pcm io.Reader) error {
		buf := make([]byte, 20*media.PCMRate*2)
		for i := 0; i < parts; i++ {
			if _, err := io.ReadFull(pcm, buf); err != nil {
				return err
			}
			want := 1001
			if i%2 == 1 {
				want = -99
			}
			for _, position := range []int{1600, len(buf) / 2, len(buf) - 1600} {
				actual := int(int16(binary.LittleEndian.Uint16(buf[position:])))
				if diff := actual - want; diff < -120 || diff > 120 {
					t.Errorf("window %d offset %d got %d want ~%d", i, position, actual, want)
				}
			}
		}
		if n, err := io.Copy(io.Discard, pcm); n != 0 || err != nil {
			t.Errorf("extra samples: %d %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertMP3(t *testing.T, w *Workspace, path string) {
	t.Helper()
	info, err := media.Run(w.ctx, "ffprobe", "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name,bit_rate,sample_rate", "-of", "csv=p=0", path)
	if err != nil || !strings.HasSuffix(path, ".mp3") || strings.TrimSpace(string(info)) != "mp3,48000,256000" {
		t.Fatalf("%s: %q (%v)", path, info, err)
	}
}

func TestLegacyAndCurrentAudioJoin(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	dir := t.TempDir()
	old, current, out := filepath.Join(dir, "旧的.wav"), filepath.Join(dir, "new.mp3"), filepath.Join(dir, "all.mp3")
	writeReviewFixture(t, old, []reviewInput{{samples: 16000, value: 1500}})
	if err := media.EncodeRecording(w.ctx, current, bytes.NewReader(bytes.Repeat([]byte{50, 240}, 48000)), 48000); err != nil {
		t.Fatal(err)
	}
	if err := media.JoinMP3(w.ctx, out, []string{old, current}, 0); err != nil {
		t.Fatal(err)
	}
	assertMP3(t, w, out)
	pcm, err := media.Run(w.ctx, "ffmpeg", "-v", "error", "-i", out, "-ar", "16000", "-f", "s16le", "pipe:1")
	if err != nil || len(pcm) != 64000 || int16(binary.LittleEndian.Uint16(pcm[16000:])) < 1000 || int16(binary.LittleEndian.Uint16(pcm[48000:])) > -3000 {
		t.Fatalf("legacy/current timeline mismatch %d %v", len(pcm), err)
	}
}

func TestDiscardOnlyUnpublishedTake(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	studio, service := NewSessionService(w), NewSegmentService(w)
	session, err := studio.CreateSessionFromMaterial(restartTestMaterial(t, w).ID)
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.SaveRecording(session.ID, 0, 1000, simRecording(400, 100))
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	if err := service.AppendRecordingPart(session.ID, id, 1000, 2000, 1, simRecording(600, -300)); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.FinishSession(session.ID); err == nil {
		t.Fatal("finished over draft")
	}
	if err := service.DiscardRecordingParts(session.ID, uuid.NewString()); err == nil {
		t.Fatal("discarded wrong take")
	}
	if err := service.DiscardRecordingParts(session.ID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.TargetAudioPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(service.partPath(session.ID, id, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := service.SaveRecording(session.ID, 1000, 3000, simRecording(452, 100)); err != nil {
		t.Fatal(err)
	}
}

func TestMaterialPracticeHistoryIsolation(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	studio, service := NewSessionService(w), NewSegmentService(w)
	material := restartTestMaterial(t, w)
	first, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetCuePoints(first.ID, []int64{1200}); err != nil {
		t.Fatal(err)
	}
	recording, err := service.SaveRecording(first.ID, 0, 3000, simRecording(1250, 99))
	if err != nil {
		t.Fatal(err)
	}
	second, err := studio.RestartPracticeInMode(first.ID, model.Simultaneous)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := service.SaveSimultaneousRecording(second.ID, 0, 3000, simRecording(3000, 101))
	if err != nil {
		t.Fatal(err)
	}
	third, err := studio.RestartPractice(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := studio.CreateSessionFromMaterial(restartTestMaterial(t, w).ID); err != nil {
		t.Fatal(err)
	} // same title, different ID
	if _, err := studio.ListMaterialSessions(""); err == nil {
		t.Fatal("grouped unrelated legacy sessions")
	}
	listing, err := NewMaterialService(w).ListMaterialsAndFolders("")
	if err != nil || listing.Activity[material.ID].Count != 2 || listing.Activity[material.ID].Last == "" {
		t.Fatalf("material activity included drafts or same-title files: %+v %v", listing.Activity, err)
	}
	rows, err := studio.ListMaterialSessions(material.ID)
	if err != nil || len(rows) != 3 || rows[0].ID != third.ID || rows[1].ID != second.ID || rows[2].ID != first.ID || rows[1].SegmentCount != 1 ||
		rows[0].SavedEndMs != 0 || rows[1].SavedEndMs != 3000 || rows[2].SavedEndMs != 3000 {
		t.Fatalf("history %+v %v", rows, err)
	}
	if err := studio.DeleteSession(second.ID); err != nil {
		t.Fatal(err)
	}
	rows, err = studio.ListMaterialSessions(material.ID)
	if err != nil || len(rows) != 2 || rows[0].ID != third.ID || rows[1].ID != first.ID {
		t.Fatalf("remaining %+v %v", rows, err)
	}
	if _, err := os.Stat(removed.TargetAudioPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, path := range []string{material.MediaPath, recording.TargetAudioPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	assertRestartCues(t, service, third.ID, []int64{1200})
}
