package media

import (
	"context"
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRMSFramesUseTwentyMillisecondDBFSBuckets(t *testing.T) {
	pcm := make([]byte, energyFrameBytes*3)
	for frame := range 3 {
		for sample := range energyFrameSamples {
			value := int16(0)
			if frame == 1 {
				value = 16384
			}
			pcm[frame*energyFrameBytes+sample*2] = byte(value)
			pcm[frame*energyFrameBytes+sample*2+1] = byte(uint16(value) >> 8)
		}
	}
	got := rmsFrames(pcm)
	if len(got) != 3 || got[0] != -127 || got[1] != -6 || got[2] != -127 {
		t.Fatalf("RMS envelope = %v, want [-127 -6 -127]", got)
	}
}

func TestEnergyPeaksFillEachFrameAcrossItsTimelineWidth(t *testing.T) {
	peaks, err := EnergyPeaks([]int8{-6, -12}, 40, 8)
	if err != nil || len(peaks) != 16 {
		t.Fatalf("energy peaks = %v, %v", peaks, err)
	}
	for bucket := range 4 {
		if peaks[bucket*2] < 0.49 || peaks[bucket*2+1] > -0.49 {
			t.Fatalf("first energy frame was not rendered across bucket %d: %v", bucket, peaks)
		}
	}
	for bucket := 4; bucket < 8; bucket++ {
		if peaks[bucket*2] < 0.24 || peaks[bucket*2+1] > -0.24 {
			t.Fatalf("second energy frame was not rendered across bucket %d: %v", bucket, peaks)
		}
	}
}

func TestSilenceCuePointsMarkLongInternalPausesOnly(t *testing.T) {
	energy := make([]int8, 440)
	for i := range energy {
		energy[i] = -127
	}
	for i := 0; i < 200; i++ {
		energy[i] = -20
		energy[240+i] = -20
	}
	if got := SilenceCuePoints(energy, 8800); !slices.Equal(got, []int64{4000}) {
		t.Fatalf("cue points = %v, want [4000]", got)
	}
	if got := SilenceCuePoints(energy[:200], 4000); len(got) != 0 {
		t.Fatalf("trailing silence generated a cue: %v", got)
	}
	shortPause := append(slices.Clone(energy[:200]), energy[200:220]...)
	shortPause = append(shortPause, energy[240:]...)
	if got := SilenceCuePoints(shortPause, int64(len(shortPause))*20); len(got) != 0 {
		t.Fatalf("short pause generated a cue: %v", got)
	}
}

func TestPropertySilenceCuePointsAreOrderedAndInsideSource(t *testing.T) {
	rng := rand.New(rand.NewSource(2026121201))
	for trial := range 500 {
		frames := rng.Intn(12000)
		energy := make([]int8, frames)
		for i := range energy {
			switch rng.Intn(5) {
			case 0:
				energy[i] = -127
			case 1:
				energy[i] = -60
			default:
				energy[i] = int8(-45 + rng.Intn(35))
			}
		}
		durationMs := int64(frames*20 + rng.Intn(20))
		cues := SilenceCuePoints(energy, durationMs)
		for i, cue := range cues {
			if cue < 3000 || cue >= durationMs {
				t.Fatalf("trial %d cue %d is outside allowed range [3000,%d)", trial, cue, durationMs)
			}
			if i > 0 && cue-cues[i-1] < 3000 {
				t.Fatalf("trial %d cues are too close: %v", trial, cues)
			}
		}
	}
}

func TestEnergyEnvelopeStreamsFFmpegPCMAndFindsPause(t *testing.T) {
	if _, err := Tool("ffmpeg"); err != nil {
		t.Skip(err)
	}
	const sampleRate = 8000
	const durationMs = 8800
	samples := int64(durationMs * sampleRate / 1000)
	pcm := make([]byte, int(samples*2))
	for sample := int64(0); sample < samples; sample++ {
		atMs := sample * 1000 / sampleRate
		value := 0.0
		if atMs < 4000 || atMs >= 4800 {
			value = math.Sin(2*math.Pi*440*float64(sample)/sampleRate) * 9000
		}
		binary.LittleEndian.PutUint16(pcm[sample*2:sample*2+2], uint16(int16(value)))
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
	path := filepath.Join(t.TempDir(), "spoken-pause.wav")
	if err := os.WriteFile(path, wav, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	energy, err := EnergyEnvelope(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(energy) != durationMs/20 {
		t.Fatalf("envelope has %d frames, want %d", len(energy), durationMs/20)
	}
	if got := SilenceCuePoints(energy, durationMs); !slices.Equal(got, []int64{4000}) {
		t.Fatalf("streamed cue points = %v, want [4000]", got)
	}
}
