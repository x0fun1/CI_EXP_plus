package media

import (
	"context"
	"math"
	"math/rand"
	"testing"
)

func TestPropertyPeaksRejectsNonPositiveBoundsWithoutPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(2026120702))
	edgeDurations := []int64{math.MinInt64, -1000, -1, 0, 1, 5000}
	edgeBuckets := []int{math.MinInt, -500, -1, 0, 1, 100}

	check := func(durationMs int64, buckets int) {
		t.Helper()
		if durationMs > 0 && buckets > 0 {
			return
		}
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("Peaks panicked for durationMs=%d buckets=%d: %v", durationMs, buckets, r)
			}
		}()
		if _, err := Peaks(context.Background(), "nonexistent.wav", durationMs, buckets); err == nil {
			t.Fatalf("expected error for invalid bounds durationMs=%d buckets=%d", durationMs, buckets)
		}
	}

	for _, d := range edgeDurations {
		for _, b := range edgeBuckets {
			check(d, b)
		}
	}
	for range 200 {
		d := int64(rng.Intn(2000) - 1000)
		b := rng.Intn(200) - 100
		if d > 0 && b > 0 {
			d = -d
		}
		check(d, b)
	}
}
