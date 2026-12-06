package service

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
	"time"
)

func TestPropertyManagedRelativePathsStayConfined(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	root := w.paths.LibraryDir()
	const sentinel = "outside the managed library"
	outside := filepath.Join(w.root, "outside.wav")
	writeRestartFixture(t, outside, sentinel)
	check := func(seed uint64) bool {
		rng := rand.New(rand.NewSource(int64(seed)))
		valid := fmt.Sprintf("case-%016x/%s", seed, storagePropertyFile(rng, 0))
		storageTestWrite(t, root, filepath.FromSlash(valid), valid)
		got, err := w.ResolveMaterialAbsPath(valid)
		if err != nil || got != filepath.Join(root, filepath.FromSlash(valid)) {
			t.Logf("valid path %q: %q, %v", valid, got, err)
			return false
		}
		storageTestRead(t, root, filepath.FromSlash(valid), valid)
		for _, invalid := range []string{"../outside.wav", valid + "/..", "./" + valid, "/" + valid,
			strings.Replace(valid, "/", "//", 1), valid + "\x00"} {
			if path, err := w.ResolveMaterialAbsPath(invalid); err == nil {
				t.Logf("invalid path %q resolved to %q", invalid, path)
				return false
			}
		}
		mixed := strings.Replace(valid, "/", `\`, 1)
		for _, candidate := range []string{mixed, `..\outside.wav`, `data\../..\outside.wav`, `C:outside.wav`, `C:\outside.wav`, `\\server\share\outside.wav`, "NUL"} {
			path, err := w.ResolveMaterialAbsPath(candidate)
			if filepath.Separator == '\\' {
				// Stored portable paths use slashes; the raw resolver must
				// reject Windows drives, devices, and nonportable separators.
				if err == nil {
					t.Logf("Windows-only path %q resolved to %q", candidate, path)
					return false
				}
			} else if err == nil {
				// Backslash and colon can be literal characters on Unix.
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
					t.Logf("path %q escaped the library as %q", candidate, path)
					return false
				}
			}
		}
		if filepath.Separator == '\\' {
			if normalized, err := w.materialMediaPath(mixed); err != nil || normalized != got {
				t.Logf("legacy mixed separators in %q: %q, %v", mixed, normalized, err)
				return false
			}
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 192, Rand: rand.New(rand.NewSource(187381))}); err != nil {
		t.Fatal(err)
	}
	storageTestRead(t, w.root, filepath.Base(outside), sentinel)
	t.Run("existing symlink outside", func(t *testing.T) {
		if err := os.Symlink(outside, filepath.Join(root, "external link.wav")); err != nil {
			t.Skipf("cannot create symbolic links: %v", err)
		}
		if path, err := w.ResolveMaterialAbsPath("external link.wav"); err == nil {
			t.Fatalf("resolved an existing symlink outside the library to %q", path)
		}
	})
}

func TestPropertyLibraryMovesPreserveOrRollBackTheTree(t *testing.T) {
	const baseSeed = 212393
	for run := range 24 {
		fault := []string{"none", "late_collision", "config_write"}[run%3]
		seed := int64(baseSeed + run)
		t.Run(fmt.Sprintf("%s_%d", fault, seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			parent := t.TempDir()
			w := testWorkspace(t, filepath.Join(parent, "portable data"))
			src := w.paths.LibraryDir()
			dst := filepath.Join(parent, "自定义 素材库")
			for i := range 2 + rng.Intn(6) {
				name := filepath.FromSlash("a-材料/" + storagePropertyFile(rng, i))
				payload := make([]byte, rng.Intn(3000))
				_, _ = rng.Read(payload)
				storageTestWrite(t, src, name, string(payload))
			}
			if err := os.Mkdir(filepath.Join(src, "空目录 #"), 0700); err != nil {
				t.Fatal(err)
			}
			storageTestWrite(t, src, "z-last.wav", fmt.Sprintf("source-%d", seed))
			storageTestWrite(t, dst, "keep.txt", fmt.Sprintf("unrelated-%d", seed))
			switch fault {
			case "late_collision":
				storageTestWrite(t, dst, "z-last.wav", fmt.Sprintf("target-%d", seed))
			case "config_write":
				config := filepath.Join(w.root, "config.json")
				if err := os.Rename(config, config+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(config, 0700); err != nil {
					t.Fatal(err)
				}
			}
			beforeSrc, beforeDst := storagePropertyTree(t, src), storagePropertyTree(t, dst)
			info, err := NewStorageService(w).ChangeLibraryPath(dst)
			if fault != "none" {
				if err == nil || !sameStorageDirectory(w.paths.LibraryDir(), src) {
					t.Fatalf("failed move changed active library: %+v, %v", info, err)
				}
				storagePropertyCheckTree(t, src, beforeSrc)
				storagePropertyCheckTree(t, dst, beforeDst)
				return
			}
			if err != nil || !sameStorageDirectory(w.paths.LibraryDir(), dst) || info.CleanupWarning != "" {
				t.Fatalf("move did not commit cleanly: %+v, %v", info, err)
			}
			maps.Copy(beforeDst, beforeSrc)
			storagePropertyCheckTree(t, src, nil)
			storagePropertyCheckTree(t, dst, beforeDst)
		})
	}
}

func TestPropertyTrashExpiryPreservesPracticeHistory(t *testing.T) {
	const seed, cases = 881201, 72
	w := testWorkspace(t, t.TempDir())
	rng := rand.New(rand.NewSource(seed))
	now := time.Date(2026, 11, 25, 12, 14, 0, 502_000_000, time.UTC)
	cutoff := now.Add(-7 * 24 * time.Hour)
	type fixture struct {
		material, name, session, segment, source, recording string
		expired                                             bool
	}
	var fixtures []fixture
	tx, err := w.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range cases {
		shift := time.Duration(rng.Intn(2_000_001)-1_000_000) * time.Nanosecond
		switch i % 9 {
		case 0:
			shift = -time.Nanosecond
		case 1:
			shift = 0
		case 2:
			shift = time.Nanosecond
		case 3:
			shift = -time.Duration(rng.Intn(10)+1) * time.Hour
		case 4:
			shift = time.Duration(rng.Intn(10)+1) * time.Hour
		}
		stamp := cutoff.Add(shift)
		deleted, dated := i%7 != 0, i%13 != 0
		var value any
		if dated {
			switch i % 3 {
			case 0:
				value = stamp
			case 1:
				zone := time.FixedZone("fixture", (rng.Intn(97)-48)*15*60)
				value = stamp.In(zone).Format(time.RFC3339Nano)
			case 2:
				value = stamp.Format("2006-01-02 15:04:05.999999999")
			}
		}
		f := fixture{
			material: storagePropertyID(1, i), session: storagePropertyID(2, i), segment: storagePropertyID(3, i),
			source: fmt.Sprintf("original-%d-%d", i, shift), recording: fmt.Sprintf("recording-%d", i),
			expired: deleted && dated && shift <= 0,
		}
		f.name = f.material + ".wav"
		storageTestWrite(t, w.paths.LibraryDir(), f.name, f.source)
		rec := recordingStoredPath(f.session, 1)
		storageTestWrite(t, w.root, filepath.FromSlash(rec), f.recording)
		if _, err := tx.Exec(`INSERT INTO materials (id,name,stored_path,media_type,duration_ms,size_bytes,is_deleted,deleted_at,cue_points_json)
			VALUES (?,?,?,'audio',1500,?,?,?,'[150,800]')`, f.material, f.name, f.name, len(f.source), deleted, value); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO sessions (id,title,media_path,media_type,duration_ms,status,material_id,cue_points_json)
			VALUES (?,'fixture','','audio',1500,'completed',?,'[300]')`, f.session, f.material); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path,source_text,target_text)
			VALUES (?,?,1,0,1100,?,'prior source text','prior translation')`, f.segment, f.session, rec); err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, f)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := NewMaterialService(w).autoCleanExpiredTrash(now); err != nil {
		t.Fatal(err)
	}
	studio, segments := NewSessionService(w), NewSegmentService(w)
	for i, f := range fixtures {
		t.Run(fmt.Sprintf("%d_case_%d", seed, i), func(t *testing.T) {
			var id string
			err := w.db.QueryRow(`SELECT id FROM materials WHERE id=?`, f.material).Scan(&id)
			if f.expired {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("expired material row survived: %q, %v", id, err)
				}
				materialFileMissing(t, filepath.Join(w.paths.LibraryDir(), f.name))
				if got := portableMediaResponse(w, "source", f.session); got.Code != http.StatusNotFound {
					t.Fatalf("expired original remained playable: HTTP %d", got.Code)
				}
				if _, err := studio.RestartPractice(f.session); !errors.Is(err, errOriginalMaterialDeleted) {
					t.Fatalf("restart error after expiry: %v", err)
				}
			} else {
				if err != nil || id != f.material {
					t.Fatalf("retained material row changed: %q, %v", id, err)
				}
				assertPortableMedia(t, w, "source", f.session, f.source)
				draft, err := studio.RestartPractice(f.session)
				if err != nil {
					t.Fatalf("restart retained practice: %v", err)
				}
				assertRestartCues(t, segments, draft.ID, []int64{150, 800})
			}
			if session, err := studio.GetSession(f.session); err != nil || session.Status != "completed" || session.MaterialID != f.material {
				t.Fatalf("historical session changed: %+v, %v", session, err)
			}
			assertRestartCues(t, segments, f.session, []int64{300})
			assertPortableMedia(t, w, "recording", f.segment, f.recording)
			if parts, err := segments.ListSegments(f.session); err != nil || len(parts) != 1 || parts[0].SourceText != "prior source text" || parts[0].TargetText != "prior translation" {
				t.Fatalf("historical transcript changed: %+v, %v", parts, err)
			}
		})
	}
}

func storagePropertyFile(rng *rand.Rand, i int) string {
	parts := make([]string, rng.Intn(4)+1)
	for pos := range len(parts) - 1 {
		parts[pos] = fmt.Sprintf("%s %d", storagePropertyWord(rng), rng.Intn(20))
	}
	parts[len(parts)-1] = fmt.Sprintf("%s #%d.wav", storagePropertyWord(rng), i)
	return strings.Join(parts, "/")
}

func storagePropertyWord(rng *rand.Rand) string {
	words := []string{"语音", "notes", "原文+译文", "(practice)", "한글", "🎧"}
	return words[rng.Intn(len(words))]
}

func storagePropertyID(kind, index int) string {
	return fmt.Sprintf("%08x-a010-4f61-bf01-%012x", kind, index)
}

type storagePropertyEntry struct {
	directory bool
	digest    [sha256.Size]byte
}

func storagePropertyTree(t *testing.T, root string) map[string]storagePropertyEntry {
	t.Helper()
	entries := make(map[string]storagePropertyEntry)
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			entries[rel] = storagePropertyEntry{directory: true}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		entries[rel] = storagePropertyEntry{digest: sha256.Sum256(data)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return entries
}

func storagePropertyCheckTree(t *testing.T, root string, want map[string]storagePropertyEntry) {
	t.Helper()
	if got := storagePropertyTree(t, root); !maps.Equal(got, want) {
		t.Fatalf("tree at %q changed: got %v, want %v", root, got, want)
	}
}
