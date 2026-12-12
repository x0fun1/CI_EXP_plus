package service

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ci-trainer/internal/media"
	"github.com/google/uuid"
)

func TestExplicitAutoGenerationReplacesPresetsAndCanRunAfterClear(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	segments := NewSegmentService(w)
	studio := NewSessionService(w)
	material := restartTestMaterial(t, w)
	prepareAutoCueFixture(t, w, material.ID)
	first, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := segments.SetCuePoints(first.ID, []int64{700, 1900}); err != nil {
		t.Fatal(err)
	}
	var autoMarked bool
	if err := w.db.QueryRow(`SELECT auto_marked FROM materials WHERE id=?`, material.ID).Scan(&autoMarked); err != nil || autoMarked {
		t.Fatalf("manual cue persistence still depends on the legacy marker: %t, %v", autoMarked, err)
	}
	if _, err := w.db.Exec(`UPDATE materials SET auto_marked=1 WHERE id=?`, material.ID); err != nil {
		t.Fatal(err)
	}
	got, err := segments.AutoGenerateCuePoints(first.ID)
	if err != nil || !slices.Equal(got, []int64{4700}) {
		t.Fatalf("explicit generation did not replace manual points despite legacy marker: %v, %v", got, err)
	}
	if got, err := segments.GetCuePoints(first.ID); err != nil || !slices.Equal(got, []int64{4700}) {
		t.Fatalf("generated points were not persisted to the current session: %v, %v", got, err)
	}
	if _, err := segments.SetCuePoints(first.ID, []int64{}); err != nil {
		t.Fatal(err)
	}
	second, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err = segments.AutoGenerateCuePoints(second.ID)
	if err != nil || !slices.Equal(got, []int64{4700}) {
		t.Fatalf("explicit generation after clearing did not recreate points: %v, %v", got, err)
	}
	if got, err := segments.GetCuePoints(second.ID); err != nil || !slices.Equal(got, []int64{4700}) {
		t.Fatalf("regenerated points were not persisted: %v, %v", got, err)
	}
}

func TestGeneratedCueValidationRequiresStrictInRangeOrder(t *testing.T) {
	for _, test := range []struct {
		name     string
		points   []int64
		duration int64
		valid    bool
	}{
		{name: "empty", points: []int64{}, duration: 1000, valid: true},
		{name: "strictly increasing", points: []int64{1, 250, 999}, duration: 1000, valid: true},
		{name: "zero", points: []int64{0}, duration: 1000},
		{name: "duration endpoint", points: []int64{1000}, duration: 1000},
		{name: "duplicate", points: []int64{200, 200}, duration: 1000},
		{name: "descending", points: []int64{300, 200}, duration: 1000},
		{name: "invalid duration", points: []int64{}, duration: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateGeneratedCuePoints(test.points, test.duration)
			if (err == nil) != test.valid {
				t.Fatalf("validation error = %v, want valid=%t", err, test.valid)
			}
		})
	}
}

func TestWaveformAndAutoCueAnalysisShareEnergyCache(t *testing.T) {
	if _, err := media.Tool("ffmpeg"); err != nil {
		t.Skip(err)
	}
	w := testWorkspace(t, t.TempDir())
	materialID := uuid.NewString()
	storedPath := materialID + ".wav"
	source := filepath.Join(w.paths.LibraryDir(), storedPath)
	if err := os.WriteFile(source, autoCueFixtureWAV(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,media_type,duration_ms,size_bytes)
		VALUES (?, 'pause.wav', ?, 'audio', 10800, ?)`, materialID, storedPath, int64(len(autoCueFixtureWAV()))); err != nil {
		t.Fatal(err)
	}
	studio := NewSessionService(w)
	session, err := studio.CreateSessionFromMaterial(materialID)
	if err != nil {
		t.Fatal(err)
	}
	peaks, err := studio.Waveform(session.ID)
	if err != nil || len(peaks) != 8000 {
		t.Fatalf("shared waveform generation returned %d peaks: %v", len(peaks), err)
	}
	cachePath := filepath.Join(w.root, "cache", "energy", materialID+".bin")
	cacheBefore, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("waveform did not create energy cache: %v", err)
	}
	segments := NewSegmentService(w)
	points, err := segments.AutoGenerateCuePoints(session.ID)
	if err != nil || !slices.Equal(points, []int64{4700}) {
		t.Fatalf("automatic cue detection returned %v: %v", points, err)
	}
	cacheAfter, err := os.Stat(cachePath)
	if err != nil || !cacheAfter.ModTime().Equal(cacheBefore.ModTime()) || cacheAfter.Size() != cacheBefore.Size() {
		t.Fatalf("auto-mark did not reuse waveform energy cache: before=%v after=%v err=%v", cacheBefore, cacheAfter, err)
	}
	if _, err := segments.SetCuePoints(session.ID, []int64{}); err != nil {
		t.Fatal(err)
	}
	restarted, err := studio.CreateSessionFromMaterial(materialID)
	if err != nil {
		t.Fatal(err)
	}
	points, err = segments.AutoMarkCuePoints(restarted.ID)
	if err != nil || !slices.Equal(points, []int64{4700}) {
		t.Fatalf("explicit regeneration did not reuse the cached envelope after clearing: %v, %v", points, err)
	}
}

func TestEnergyCacheValidatesSourceFingerprintAndPayload(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.wav")
	if err := os.WriteFile(source, []byte("source-audio"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, "cache", "energy", "sample.bin")
	want := []media.EnergyFrame{{RMSDB: -127, PeakDB: -127}, {RMSDB: -40, PeakDB: -37}, {RMSDB: -20, PeakDB: -18}, {RMSDB: 0, PeakDB: 0}}
	if err := writeEnergyCache(cache, info, 60000, want); err != nil {
		t.Fatal(err)
	}
	got, ok := readEnergyCache(cache, info, 60000)
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("cached envelope = %v, valid=%t", got, ok)
	}
	if _, ok := readEnergyCache(cache, info, 60001); ok {
		t.Fatal("cache with mismatched duration was accepted")
	}
	contents, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	contents[len(contents)-1] ^= 0x7f
	if err := os.WriteFile(cache, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readEnergyCache(cache, info, 60000); ok {
		t.Fatal("corrupted cache payload was accepted")
	}
	if err := writeEnergyCache(cache, info, 60000, want); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("changed-source-content"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readEnergyCache(cache, changed, 60000); ok {
		t.Fatal("cache for an older source fingerprint was accepted")
	}
}

func TestAutoMarkDoesNotSetMarkerWhenSourceAnalysisFails(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	studio := NewSessionService(w)
	segments := NewSegmentService(w)
	material := restartTestMaterial(t, w)
	session, err := studio.CreateSessionFromMaterial(material.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := segments.AutoMarkCuePoints(session.ID); err == nil {
		t.Fatal("invalid audio fixture unexpectedly produced a successful analysis")
	}
	var autoMarked bool
	var cues []byte
	if err := w.db.QueryRowContext(context.Background(), `SELECT auto_marked,cue_points_json FROM materials WHERE id=?`, material.ID).
		Scan(&autoMarked, &cues); err != nil {
		t.Fatal(err)
	}
	if autoMarked || cues != nil {
		t.Fatalf("failed analysis committed state: auto_marked=%t cues=%q", autoMarked, cues)
	}
}

func TestCancelAutoMarkWaitsForActiveAnalysisToExit(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	segments := NewSegmentService(w)
	sessionID := uuid.NewString()
	ctx, release, err := segments.beginCueAnalysis(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	canceled := make(chan struct{})
	go func() {
		segments.CancelAutoMarkCuePoints(sessionID)
		close(canceled)
	}()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("active auto-mark context was not canceled")
	}
	select {
	case <-canceled:
		t.Fatal("cancel returned before analysis cleanup")
	default:
	}
	release()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not wait for analysis cleanup")
	}
}

func BenchmarkReadEnergyCacheHour(b *testing.B) {
	root := b.TempDir()
	source := filepath.Join(root, "source.wav")
	if err := os.WriteFile(source, []byte("source"), 0600); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		b.Fatal(err)
	}
	cache := filepath.Join(root, "cache", "energy", "sample.bin")
	energy := make([]media.EnergyFrame, 180000)
	for index := range energy {
		level := int8(-60 + index%40)
		energy[index] = media.EnergyFrame{RMSDB: level, PeakDB: level + 4}
	}
	if err := writeEnergyCache(cache, info, 3600000, energy); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, ok := readEnergyCache(cache, info, 3600000); !ok {
			b.Fatal("energy cache was rejected")
		}
	}
}

func BenchmarkCachedAutoCueHour(b *testing.B) {
	root := b.TempDir()
	source := filepath.Join(root, "source.wav")
	if err := os.WriteFile(source, []byte("source"), 0600); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		b.Fatal(err)
	}
	cache := filepath.Join(root, "cache", "energy", "sample.bin")
	energy := make([]media.EnergyFrame, 180000)
	for index := range energy {
		if index%10000 < 8000 {
			energy[index] = media.EnergyFrame{RMSDB: -22, PeakDB: -18}
		} else {
			energy[index] = media.EnergyFrame{RMSDB: -127, PeakDB: -127}
		}
	}
	if err := writeEnergyCache(cache, info, 3600000, energy); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		cached, ok := readEnergyCache(cache, info, 3600000)
		if !ok {
			b.Fatal("energy cache was rejected")
		}
		media.SilenceCuePoints(cached, 3600000)
	}
}

func autoCueFixtureWAV() []byte {
	const sampleRate = 8000
	const durationMs = 10800
	samples := int64(durationMs * sampleRate / 1000)
	pcm := make([]byte, int(samples*2))
	for sample := int64(0); sample < samples; sample++ {
		atMs := sample * 1000 / sampleRate
		if atMs < 4000 || atMs >= 6800 {
			value := int16(math.Sin(2*math.Pi*440*float64(sample)/sampleRate) * 9000)
			binary.LittleEndian.PutUint16(pcm[sample*2:sample*2+2], uint16(value))
		}
	}
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	copy(wav[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], sampleRate)
	binary.LittleEndian.PutUint32(wav[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
	copy(wav[44:], pcm)
	return wav
}

func prepareAutoCueFixture(t *testing.T, w *Workspace, materialID string) {
	t.Helper()
	data := autoCueFixtureWAV()
	path := filepath.Join(w.paths.LibraryDir(), materialID+".wav")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`UPDATE materials SET duration_ms=10800,size_bytes=? WHERE id=?`, len(data), materialID); err != nil {
		t.Fatal(err)
	}
}
