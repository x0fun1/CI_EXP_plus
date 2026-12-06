package service

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

const (
	audioPropertySeed     = 0x4349455850
	audioPropertySession  = "a33cdb0a-b0a0-45d1-8e78-42d99d7c82af"
	audioPropertyMSFactor = 16 // PCM samples per millisecond at 16 kHz.
)

type audioPropertyPair struct {
	GapMs, SourceMs, SequenceGap, TargetSamples int
	EmptySourceText, EmptyTargetText            bool
}

type audioPropertyTimeline []audioPropertyPair

func (audioPropertyTimeline) Generate(r *rand.Rand, size int) reflect.Value {
	pairs := make(audioPropertyTimeline, 2+r.Intn(max(1, min(size, 7))))
	for i := range pairs {
		target := 1 + r.Intn(580)
		if r.Intn(3) == 0 {
			target = 1 + r.Intn(7) // Widths below the rounded millisecond display unit.
		}
		pairs[i] = audioPropertyPair{GapMs: r.Intn(13), SourceMs: 1 + r.Intn(42), SequenceGap: r.Intn(4), TargetSamples: target,
			EmptySourceText: r.Intn(4) == 0, EmptyTargetText: r.Intn(3) == 0}
	}
	return reflect.ValueOf(pairs)
}

func (pairs audioPropertyTimeline) practice() (model.Session, []model.Segment) {
	session := model.Session{ID: audioPropertySession, Title: "属性测试", Status: "completed", MediaType: "audio"}
	segments := make([]model.Segment, len(pairs))
	var seq int
	for i, input := range pairs {
		seq += 1 + input.SequenceGap
		start := session.DurationMs + int64(input.GapMs)
		end := start + int64(input.SourceMs)
		segment := model.Segment{SessionID: session.ID, SeqIndex: seq, SourceStartMs: start, SourceEndMs: end,
			TargetDurationMs: max(1, int64(input.TargetSamples/audioPropertyMSFactor)), ASRStatus: "done"}
		if !input.EmptySourceText {
			segment.SourceText = fmt.Sprintf("原句%04d", seq)
		}
		if !input.EmptyTargetText {
			segment.TargetText = fmt.Sprintf("译句%04d", seq)
		}
		segments[i], session.DurationMs = segment, end
	}
	session.DurationMs += 15 // A suffix after the final selected interval.
	return session, segments
}

func auditQuick(t *testing.T, count int, seed int64, property any) {
	t.Helper()
	if err := quick.Check(property, &quick.Config{MaxCount: count, Rand: rand.New(rand.NewSource(seed))}); err != nil {
		t.Fatalf("seed %#x: %v", seed, err)
	}
}

func TestReviewTimelineProperty(t *testing.T) {
	auditQuick(t, 256, audioPropertySeed, func(input audioPropertyTimeline, choice uint8) bool {
		session, segments := input.practice()
		if err := validateReviewTimeline(session, segments); err != nil {
			t.Logf("rejected generated valid timeline: %v", err)
			return false
		}
		i := 1 + int(choice)%(len(segments)-1)
		changes := []struct {
			name   string
			mutate func([]model.Segment)
		}{
			{"zero sequence", func(s []model.Segment) { s[0].SeqIndex = 0 }},
			{"repeated sequence", func(s []model.Segment) { s[i].SeqIndex = s[i-1].SeqIndex }},
			{"out of order", func(s []model.Segment) { s[i], s[i-1] = s[i-1], s[i] }},
			{"one millisecond overlap", func(s []model.Segment) { s[i].SourceStartMs = s[i-1].SourceEndMs - 1 }},
			{"negative start", func(s []model.Segment) { s[0].SourceStartMs = -1 }},
			{"empty source interval", func(s []model.Segment) { s[i].SourceEndMs = s[i].SourceStartMs }},
			{"source past end", func(s []model.Segment) { s[len(s)-1].SourceEndMs = session.DurationMs + 1 }},
			{"foreign segment", func(s []model.Segment) { s[i].SessionID = "other-session" }},
		}
		for _, change := range changes {
			changed := slices.Clone(segments)
			change.mutate(changed)
			if validateReviewTimeline(session, changed) == nil {
				t.Log("accepted invalid timeline:", change.name)
				return false
			}
		}
		return validateReviewTimeline(session, nil) != nil
	})
}

func TestReviewSampleClockProperty(t *testing.T) {
	auditQuick(t, 512, audioPropertySeed+1, func(raw uint32) bool {
		sample := int64(raw) % (reviewPCMMaxSize/2 + 1)
		ms := reviewMilliseconds(sample)
		// The exact sample map is retained separately. Its display is monotone,
		// exact on the millisecond grid, and at most half a step away elsewhere.
		return ms == nearestAudioMillisecond(sample) &&
			reviewMilliseconds(sample+1) >= ms &&
			reviewMilliseconds(audioPropertyMSFactor*ms) == ms
	})
}

func TestReviewCacheSamplePartitionProperty(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	if err := os.MkdirAll(w.sessionDir(audioPropertySession), 0700); err != nil {
		t.Fatal(err)
	}
	path := w.mergedReviewPath(audioPropertySession)
	auditQuick(t, 96, audioPropertySeed+2, func(input audioPropertyTimeline, choice uint8) bool {
		session, segments := input.practice()
		session.MergedAudioPath = path
		var samples int64
		for i, pair := range input {
			segment := &segments[i]
			segment.MergedSourceEndSample = samples + int64(pair.SourceMs*audioPropertyMSFactor)
			segment.MergedTargetEndSample = segment.MergedSourceEndSample + int64(pair.TargetSamples)
			segment.MergedSourceStartMs = nearestAudioMillisecond(samples)
			segment.MergedSourceEndMs = nearestAudioMillisecond(segment.MergedSourceEndSample)
			segment.MergedTargetStartMs = segment.MergedSourceEndMs
			segment.MergedTargetEndMs = nearestAudioMillisecond(segment.MergedTargetEndSample)
			samples = segment.MergedTargetEndSample
		}
		writeReviewFixture(t, path, []reviewInput{{samples: int(samples)}})
		wave, err := w.cachedReviewAudio(session, segments)
		if err != nil {
			t.Log("rejected valid partition:", err)
			return false
		}
		valid := wave.samples == samples
		wave.file.Close()
		// Keep presentation fields coherent when creating zero-sample clips or
		// stepping past EOF, so the sample-domain check must reject them.
		i := int(choice) % len(segments)
		zeroSource := slices.Clone(segments)
		start := int64(0)
		if i > 0 {
			start = segments[i-1].MergedTargetEndSample
		}
		zeroSource[i].MergedSourceEndSample = start
		zeroSource[i].MergedSourceEndMs = nearestAudioMillisecond(start)
		zeroSource[i].MergedTargetStartMs = zeroSource[i].MergedSourceEndMs
		zeroTarget := slices.Clone(segments)
		zeroTarget[i].MergedTargetEndSample = zeroTarget[i].MergedSourceEndSample
		zeroTarget[i].MergedTargetEndMs = zeroTarget[i].MergedSourceEndMs
		beyondEOF := slices.Clone(segments)
		beyondEOF[len(segments)-1].MergedTargetEndSample = samples + 1
		beyondEOF[len(segments)-1].MergedTargetEndMs = nearestAudioMillisecond(samples + 1)
		changedClock := slices.Clone(segments)
		changedClock[i].MergedTargetStartMs++
		for _, invalid := range [][]model.Segment{zeroSource, zeroTarget, beyondEOF, changedClock} {
			if wave, err := w.cachedReviewAudio(session, invalid); err == nil {
				wave.file.Close()
				t.Log("accepted invalid partition:", invalid)
				return false
			}
		}
		return valid
	})
}

func nearestAudioMillisecond(sample int64) int64 {
	return int64(math.Round(float64(sample) / audioPropertyMSFactor))
}

func TestReviewMarkdownTextPairingProperty(t *testing.T) {
	auditQuick(t, 160, audioPropertySeed+3, func(input audioPropertyTimeline) bool {
		session, segments := input.practice()
		report := markdownReport(session, segments)
		blocks := strings.Split(report, "\n## 片段 ")
		if len(blocks) != len(segments)+1 {
			return false
		}
		transcript := func(text string) string {
			if text == "" {
				text = "未识别到语音。"
			}
			return "> " + text
		}
		for i, segment := range segments {
			name, original, ok := strings.Cut(blocks[i+1], "### 原文（")
			seq, err := strconv.Atoi(strings.TrimSpace(name))
			sourceHeader, original, closed := strings.Cut(original, "）")
			start, end, hasRange := strings.Cut(sourceHeader, " – ")
			original, translated, paired := strings.Cut(original, "### 译文（")
			targetDuration, translated, targetClosed := strings.Cut(translated, "）")
			if !(ok && closed && hasRange && paired && targetClosed) || err != nil || seq != segment.SeqIndex ||
				parseAuditTimestamp(start) != segment.SourceStartMs || parseAuditTimestamp(end) != segment.SourceEndMs ||
				parseAuditTimestamp(targetDuration) != segment.TargetDurationMs || strings.TrimSpace(original) != transcript(segment.SourceText) ||
				strings.TrimSpace(translated) != transcript(segment.TargetText) {
				t.Logf("report block %d doesn't match its original/translation: %q", i+1, blocks[i+1])
				return false
			}
		}
		return true
	})
}

func parseAuditTimestamp(value string) int64 {
	clock, err := time.Parse("15:04:05.000", value)
	if err != nil {
		return -1
	}
	return int64(((clock.Hour()*60+clock.Minute())*60+clock.Second())*1000 + clock.Nanosecond()/1e6)
}

func TestReviewGeneratedRealFFmpegAlignment(t *testing.T) {
	if _, err := media.Tool("ffmpeg"); err != nil {
		t.Skip(err)
	}
	rng := rand.New(rand.NewSource(audioPropertySeed + 4))
	for trial := range 4 {
		pairs := audioPropertyTimeline(nil).Generate(rng, 3).Interface().(audioPropertyTimeline)
		if trial == 0 {
			pairs = pairs[:1]
			pairs[0].TargetSamples = 1
		}
		t.Run(fmt.Sprintf("case_%d", trial), func(t *testing.T) {
			w, session, segments, sourcePCM, targetPCM := writeAudioPropertyPractice(t, pairs)
			wave, err := w.review.mergeAudio(w.ctx, session, segments, func(int) {})
			if err != nil {
				t.Fatalf("input %+v: %v", pairs, err)
			}
			defer wave.file.Close()
			segments, err = db.Segments(w.ctx, w.db, session.ID)
			if err != nil || len(segments) != len(pairs) {
				t.Fatalf("persisted mapping count %d, err=%v", len(segments), err)
			}
			_, originalTimeline := pairs.practice()
			var expected []byte
			var offset int64
			cut := filepath.Join(w.root, "recovered.wav")
			for i, segment := range segments {
				original := originalTimeline[i]
				if segment.SeqIndex != original.SeqIndex || segment.SourceStartMs != original.SourceStartMs || segment.SourceEndMs != original.SourceEndMs {
					t.Fatalf("merge changed original interval %d: %+v", i+1, segment)
				}
				source := sourcePCM[original.SourceStartMs*audioPropertyMSFactor*2 : original.SourceEndMs*audioPropertyMSFactor*2]
				endSource := segment.MergedSourceEndSample
				endTarget := segment.MergedTargetEndSample
				for _, span := range []struct {
					from, to int64
					want     []byte
				}{{offset, endSource, source}, {endSource, endTarget, targetPCM[i]}} {
					if err := wave.cut(w.ctx, cut, span.from, span.to); err != nil {
						t.Fatal(err)
					}
					raw, err := os.ReadFile(cut)
					if err != nil {
						t.Fatal(err)
					}
					got, err := media.WAVPCM(raw)
					if err != nil || !bytes.Equal(got, span.want) {
						t.Fatalf("pair %d recovered samples [%d,%d) don't match input (%d vs %d bytes): %v", i+1, span.from, span.to, len(got), len(span.want), err)
					}
					expected = append(expected, span.want...)
				}
				offset = endTarget
			}
			merged := make([]byte, wave.samples*2)
			if _, err := wave.file.ReadAt(merged, wave.dataOffset); err != nil || offset != wave.samples || !bytes.Equal(merged, expected) {
				t.Fatalf("fused PCM does not match the expected complete source/target alternation: %v", err)
			}
		})
	}
}

func TestReviewRejectsEmptyTargetAudioBeforeASR(t *testing.T) {
	if _, err := media.Tool("ffmpeg"); err != nil {
		t.Skip(err)
	}
	w, session, _, _, _ := writeAudioPropertyPractice(t, audioPropertyTimeline{{SourceMs: 17, TargetSamples: 0}})
	acquired := false
	w.review.acquireModel = func() (model.ASRModelInfo, func(), error) {
		acquired = true
		return model.ASRModelInfo{}, nil, errNoActiveASRModel
	}
	if err := w.review.ProcessSessionForReview(session.ID); err != nil {
		t.Fatal(err)
	}
	waitReview(t, w.review, session.ID)
	state, err := w.review.GetReviewProgress(session.ID)
	if err != nil || state.Stage != "error" || acquired {
		t.Fatalf("an empty recording must not be converted into a translation clip: %+v, acquired=%t, err=%v", state, acquired, err)
	}
	assertFusionUnpublished(t, w, session.ID)
}

func writeAudioPropertyPractice(t *testing.T, input audioPropertyTimeline) (*Workspace, model.Session, []model.Segment, []byte, [][]byte) {
	t.Helper()
	w := testWorkspace(t, t.TempDir())
	session, segments := input.practice()
	write := func(name string, samples int, amplitude func(int) int16) (string, []byte) {
		path := filepath.Join(w.root, name)
		header := reviewWAVHeader(uint32(samples * 2))
		data := make([]byte, len(header)+samples*2)
		copy(data, header[:])
		for sample := range samples {
			binary.LittleEndian.PutUint16(data[len(header)+sample*2:], uint16(amplitude(sample)))
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path, data[len(header):]
	}
	path, source := write("原声's fixture.wav", int(session.DurationMs)*audioPropertyMSFactor, func(i int) int16 { return int16(500 + 23*i%12000) })
	session.MediaPath = path
	if _, err := w.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status) VALUES (?,?,?,?,?,?)`,
		session.ID, session.Title, session.MediaPath, session.MediaType, session.DurationMs, session.Status); err != nil {
		t.Fatal(err)
	}
	targets := make([][]byte, len(input))
	for i, pair := range input {
		segment := &segments[i]
		segment.ID = uuid.NewString()
		segment.TargetAudioPath, targets[i] = write(fmt.Sprintf("译文 %d.wav", i), pair.TargetSamples, func(j int) int16 { return -int16(1200 + i*2048 + j) })
		if _, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path) VALUES (?,?,?,?,?,?)`,
			segment.ID, segment.SessionID, segment.SeqIndex, segment.SourceStartMs, segment.SourceEndMs, segment.TargetAudioPath); err != nil {
			t.Fatal(err)
		}
	}
	return w, session, segments, source, targets
}
