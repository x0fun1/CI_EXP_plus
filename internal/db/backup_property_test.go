package db

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func TestPruneUpgradeBackupsRetainsMultiDigitVersionCounterexample(t *testing.T) {
	dir := t.TempDir()
	oldNames := []string{
		"app_v2_20261201T000000.000000000Z.db",
		"app_v5_20261202T000000.000000000Z.db",
		"app_v7_20261203T000000.000000000Z.db",
		"app_v8_20261204T000000.000000000Z.db",
		"app_v9_20261205T000000.000000000Z.db",
	}
	newest := "app_v10_20261207T120000.000000000Z.db"
	for _, name := range append(oldNames, newest) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("snap"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneUpgradeBackups(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, newest)); err != nil {
		t.Fatalf("newest multi-digit backup %s was erroneously deleted: %v", newest, err)
	}
	if _, err := os.Stat(filepath.Join(dir, oldNames[0])); !os.IsNotExist(err) {
		t.Fatalf("oldest backup %s should have been pruned, err=%v", oldNames[0], err)
	}
}

func TestPropertyPruneUpgradeBackupsRetainsNewestFive(t *testing.T) {
	rng := rand.New(rand.NewSource(2026120701))
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	decoys := []string{"readme.txt", "app_v10_badstamp.db", "app_v-1_20260101T000000.000000000Z.db", "notes.db"}

	for trial := range 60 {
		dir := t.TempDir()
		for _, decoy := range decoys {
			if err := os.WriteFile(filepath.Join(dir, decoy), []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		type spec struct {
			name    string
			version int
			at      time.Time
		}
		count := rng.Intn(14) + 1
		generated := make([]spec, 0, count)
		seen := make(map[string]bool, count)
		for len(generated) < count {
			version := rng.Intn(250)
			at := base.Add(time.Duration(rng.Int63n(int64(365*24*time.Hour))) + time.Duration(rng.Intn(999999999)))
			name := fmt.Sprintf("app_v%d_%s.db", version, at.Format("20060102T150405.000000000Z"))
			if seen[name] {
				continue
			}
			seen[name] = true
			generated = append(generated, spec{name: name, version: version, at: at})
			if err := os.WriteFile(filepath.Join(dir, name), []byte("snap"), 0600); err != nil {
				t.Fatal(err)
			}
		}

		if err := pruneUpgradeBackups(dir); err != nil {
			t.Fatalf("trial %d prune failed: %v", trial, err)
		}

		sort.Slice(generated, func(i, j int) bool {
			if !generated[i].at.Equal(generated[j].at) {
				return generated[i].at.After(generated[j].at)
			}
			if generated[i].version != generated[j].version {
				return generated[i].version > generated[j].version
			}
			return generated[i].name > generated[j].name
		})
		wantKept := make(map[string]bool)
		for _, decoy := range decoys {
			wantKept[decoy] = true
		}
		for _, s := range generated[:min(retainedUpgradeBackups, len(generated))] {
			wantKept[s.name] = true
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != len(wantKept) {
			t.Fatalf("trial %d: got %d files, want %d", trial, len(entries), len(wantKept))
		}
		for _, entry := range entries {
			if !wantKept[entry.Name()] {
				t.Fatalf("trial %d: unexpected retained file %s", trial, entry.Name())
			}
		}
	}
}
