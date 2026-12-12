package service

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
	"unicode"

	"ci-trainer/internal/model"
	"github.com/google/uuid"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

func TestDecimalDigitValueExhaustiveUnicode(t *testing.T) {
	var ndCount int
	for r := rune(0); r <= unicode.MaxRune; r++ {
		isNd := unicode.Is(unicode.Nd, r)
		if r >= 0x80 && isNonASCIIDecimalDigit(r) != isNd {
			t.Fatalf("isNonASCIIDecimalDigit(%U) = %v, want %v", r, !isNd, isNd)
		}
		digit, ok := decimalDigitValue(r)
		if ok != isNd {
			t.Fatalf("decimalDigitValue(%U) ok = %v, want %v", r, ok, isNd)
		}
		if ok {
			ndCount++
			if digit < 0 || digit > 9 {
				t.Fatalf("decimalDigitValue(%U) = %d, out of [0,9]", r, digit)
			}
			if r >= '0' && r <= '9' && digit != int(r-'0') {
				t.Fatalf("ASCII digit %q = %d", r, digit)
			}
		}
	}
	if ndCount < 600 || ndCount%10 != 0 {
		t.Fatalf("unexpected Unicode Nd count: %d", ndCount)
	}
}

func TestPropertyNaturalSortKeyMatchesReferenceAndStrictWeakOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(2026120703))
	tokens := []string{
		"", " ", "\t", "Unit", "unit", "UNIT", "北京", "上海", "广州", "深圳",
		"第", "场次", ".mp3", ".WAV", "-", "_", "\u200b", "a\u0301", "\u00e1",
		"0", "00", "01", "1", "2", "02", "10", "010", "99", "100",
		"٠", "١", "٢", "١٠", "０", "１", "２", "１０",
	}
	samples := make([]string, 0, 220)
	samples = append(samples, "", "   ", "0", "00", "000", "01", "1", "001", "10", "2",
		"Unit 2", "unit 02", "Unit 10", "Unit ٢", "Unit ١٠", "北京", "上海", "\u200b", "\u200b1", "1\u200b")
	for len(samples) < 220 {
		parts := rng.Intn(5) + 1
		var s string
		for range parts {
			s += tokens[rng.Intn(len(tokens))]
		}
		samples = append(samples, s)
	}

	refCollator := collate.New(language.Chinese, collate.IgnoreCase)
	engine := acquireSortEngine()
	defer releaseSortEngine(engine)

	keys := make([][]byte, len(samples))
	for i, s := range samples {
		keys[i] = append([]byte(nil), engine.appendNaturalSortKey(nil, s)...)
	}

	sign := func(v int) int {
		switch {
		case v < 0:
			return -1
		case v > 0:
			return 1
		default:
			return 0
		}
	}

	for i := range samples {
		if !bytes.Equal(keys[i], keys[i]) {
			t.Fatalf("key not reflexive for %q", samples[i])
		}
		for j := i + 1; j < len(samples); j++ {
			got := sign(bytes.Compare(keys[i], keys[j]))
			want := sign(naturalMaterialNameCompare(refCollator, samples[i], samples[j]))
			if got != want {
				t.Fatalf("key order mismatch for %q vs %q: key=%d ref=%d", samples[i], samples[j], got, want)
			}
			rev := sign(bytes.Compare(keys[j], keys[i]))
			if rev != -got {
				t.Fatalf("asymmetry failed for %q vs %q: %d vs %d", samples[i], samples[j], got, rev)
			}
		}
	}

	for range 2000 {
		a, b, c := rng.Intn(len(samples)), rng.Intn(len(samples)), rng.Intn(len(samples))
		ab := bytes.Compare(keys[a], keys[b])
		bc := bytes.Compare(keys[b], keys[c])
		ac := bytes.Compare(keys[a], keys[c])
		if ab < 0 && bc < 0 && !(ac < 0) {
			t.Fatalf("transitivity violated: %q < %q < %q", samples[a], samples[b], samples[c])
		}
		if ab == 0 && bc == 0 && ac != 0 {
			t.Fatalf("equivalence transitivity violated: %q == %q == %q", samples[a], samples[b], samples[c])
		}
	}

	for _, dir := range []materialSortDirection{materialSortAscending, materialSortDescending} {
		items := make([]model.Material, len(samples))
		for i, s := range samples {
			items[i] = model.Material{ID: fmt.Sprintf("id-%04d", len(samples)-i), Name: s}
		}
		sortMaterials(items, dir)
		for i := 1; i < len(items); i++ {
			cmp := naturalMaterialNameCompare(refCollator, items[i-1].Name, items[i].Name)
			if cmp == 0 {
				if items[i-1].ID > items[i].ID {
					t.Fatalf("dir=%s tie-break violated at %d: %s > %s", dir, i, items[i-1].ID, items[i].ID)
				}
			} else if (dir == materialSortAscending && cmp > 0) || (dir == materialSortDescending && cmp < 0) {
				t.Fatalf("dir=%s order violated at %d: %q vs %q (cmp=%d)", dir, i, items[i-1].Name, items[i].Name, cmp)
			}
		}
	}
}

func TestPropertyMaterialFolderTreeBijectionAndOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(2026120704))
	names := []string{"CATTI 2", "CATTI 10", "catti 02", "北京", "上海", "Unit 1", "Unit 12", "Unit 3"}

	for trial := range 250 {
		n := rng.Intn(25)
		folders := make([]model.MaterialFolder, n)
		for i := range n {
			folders[i] = model.MaterialFolder{
				ID:   fmt.Sprintf("f-%03d", i),
				Name: fmt.Sprintf("%s %d", names[rng.Intn(len(names))], rng.Intn(20)),
			}
		}
		for i := range n {
			switch rng.Intn(6) {
			case 0, 1:
				folders[i].ParentID = ""
			case 2:
				folders[i].ParentID = "deleted-or-missing-parent"
			default:
				folders[i].ParentID = folders[rng.Intn(n)].ID
			}
		}
		dir := materialSortAscending
		if trial%2 == 1 {
			dir = materialSortDescending
		}
		out := materialFolderTree(folders, dir)
		if len(out) != n {
			t.Fatalf("trial %d: dropped or duplicated folders: got %d, want %d", trial, len(out), n)
		}
		pos := make(map[string]int, n)
		for i, f := range out {
			if _, dup := pos[f.ID]; dup {
				t.Fatalf("trial %d: duplicate folder %s", trial, f.ID)
			}
			pos[f.ID] = i
		}
		reachable := map[string]bool{"": true}
		changed := true
		for changed {
			changed = false
			for _, f := range folders {
				if !reachable[f.ID] && reachable[f.ParentID] {
					reachable[f.ID] = true
					changed = true
				}
			}
		}
		for _, f := range folders {
			if f.ParentID != "" && reachable[f.ID] {
				if pos[f.ParentID] >= pos[f.ID] {
					t.Fatalf("trial %d: parent %s (pos %d) not before child %s (pos %d)", trial, f.ParentID, pos[f.ParentID], f.ID, pos[f.ID])
				}
			}
		}
	}
}

func TestRestoreFolderHandlesLegacyTimestampFormats(t *testing.T) {
	w, err := OpenWorkspace(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	svc := NewMaterialService(w)

	for _, format := range []string{"2026-12-07 13:38:00", "2026-12-07T13:38:00Z"} {
		parent, err := svc.CreateFolder("Parent " + format)
		if err != nil {
			t.Fatal(err)
		}
		child, err := svc.CreateFolderInFolder("Child "+format, parent.ID)
		if err != nil {
			t.Fatal(err)
		}
		otherDeletedAt := "2026-12-05 10:00:00"
		matWithFolder := uuid.NewString()
		matEarlier := uuid.NewString()
		ctx := context.Background()
		if _, err := w.db.ExecContext(ctx, `INSERT INTO materials
			(id,name,stored_path,media_type,duration_ms,size_bytes,folder_id,is_deleted,deleted_at,deleted_with_folder)
			VALUES (?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?)`,
			matWithFolder, "with-folder.wav", "", "audio", 1000, 100, child.ID, 1, format, 1,
			matEarlier, "earlier.wav", "", "audio", 1000, 100, child.ID, 1, otherDeletedAt, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := w.db.ExecContext(ctx, `UPDATE material_folders SET is_deleted=1,deleted_at=? WHERE id IN (?,?)`, format, parent.ID, child.ID); err != nil {
			t.Fatal(err)
		}

		if err := svc.RestoreFolder(parent.ID); err != nil {
			t.Fatalf("RestoreFolder(%s) failed: %v", format, err)
		}
		var childDeleted, withDeleted, earlierDeleted int
		if err := w.db.QueryRowContext(ctx, `SELECT is_deleted FROM material_folders WHERE id=?`, child.ID).Scan(&childDeleted); err != nil {
			t.Fatal(err)
		}
		if err := w.db.QueryRowContext(ctx, `SELECT is_deleted FROM materials WHERE id=?`, matWithFolder).Scan(&withDeleted); err != nil {
			t.Fatal(err)
		}
		if err := w.db.QueryRowContext(ctx, `SELECT is_deleted FROM materials WHERE id=?`, matEarlier).Scan(&earlierDeleted); err != nil {
			t.Fatal(err)
		}
		if childDeleted != 0 || withDeleted != 0 {
			t.Fatalf("format %q: expected child & paired material restored, got childDeleted=%d withDeleted=%d", format, childDeleted, withDeleted)
		}
		if earlierDeleted != 1 {
			t.Fatalf("format %q: independently deleted material should remain in trash", format)
		}
	}
}

func TestPropertyNestedFolderOperationsPreserveReachability(t *testing.T) {
	rng := rand.New(rand.NewSource(2026120705))
	w, err := OpenWorkspace(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	svc := NewMaterialService(w)
	ctx := context.Background()

	var folderIDs []string
	var materialIDs []string

	checkInvariants := func(step int) {
		t.Helper()
		var brokenFolders int
		if err := w.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM material_folders f
			WHERE COALESCE(f.is_deleted,0)=0 AND COALESCE(f.parent_id,'')!=''
			AND NOT EXISTS (SELECT 1 FROM material_folders p WHERE p.id=f.parent_id AND COALESCE(p.is_deleted,0)=0)`).Scan(&brokenFolders); err != nil {
			t.Fatal(err)
		}
		if brokenFolders != 0 {
			t.Fatalf("step %d: found %d active folders under missing/deleted parents", step, brokenFolders)
		}
		var brokenMaterials int
		if err := w.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM materials m
			WHERE COALESCE(m.is_deleted,0)=0 AND COALESCE(m.folder_id,'')!=''
			AND NOT EXISTS (SELECT 1 FROM material_folders f WHERE f.id=m.folder_id AND COALESCE(f.is_deleted,0)=0)`).Scan(&brokenMaterials); err != nil {
			t.Fatal(err)
		}
		if brokenMaterials != 0 {
			t.Fatalf("step %d: found %d active materials under missing/deleted folders", step, brokenMaterials)
		}
		tree, err := svc.ListFolderTree()
		if err != nil {
			t.Fatalf("step %d ListFolderTree: %v", step, err)
		}
		var activeFolders int
		if err := w.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM material_folders WHERE COALESCE(is_deleted,0)=0`).Scan(&activeFolders); err != nil {
			t.Fatal(err)
		}
		if len(tree) != activeFolders {
			t.Fatalf("step %d: ListFolderTree returned %d, active count = %d", step, len(tree), activeFolders)
		}
	}

	for step := range 80 {
		switch rng.Intn(7) {
		case 0, 1:
			parent := ""
			if len(folderIDs) > 0 && rng.Intn(3) != 0 {
				parent = folderIDs[rng.Intn(len(folderIDs))]
			}
			if f, err := svc.CreateFolderInFolder(fmt.Sprintf("Dir %d", step), parent); err == nil {
				folderIDs = append(folderIDs, f.ID)
			}
		case 2:
			id := uuid.NewString()
			target := ""
			if len(folderIDs) > 0 && rng.Intn(2) == 0 {
				target = folderIDs[rng.Intn(len(folderIDs))]
			}
			var active int
			if target == "" || (w.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM material_folders WHERE id=? AND COALESCE(is_deleted,0)=0`, target).Scan(&active) == nil && active == 1) {
				if _, err := w.db.ExecContext(ctx, `INSERT INTO materials (id,name,stored_path,media_type,duration_ms,size_bytes,folder_id,created_at)
					VALUES (?,?,?,?,?,?,?,?)`, id, fmt.Sprintf("Mat %d.wav", step), "", "audio", 1000, 100, target, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				materialIDs = append(materialIDs, id)
			}
		case 3:
			if len(materialIDs) > 0 {
				target := ""
				if len(folderIDs) > 0 && rng.Intn(2) == 0 {
					target = folderIDs[rng.Intn(len(folderIDs))]
				}
				if rng.Intn(3) == 0 {
					id := materialIDs[rng.Intn(len(materialIDs))]
					var before string
					_ = w.db.QueryRowContext(ctx, `SELECT COALESCE(folder_id,'') FROM materials WHERE id=?`, id).Scan(&before)
					if err := svc.MoveMaterials([]string{id, uuid.NewString()}, target); err == nil {
						t.Fatalf("step %d: MoveMaterials accepted nonexistent ID", step)
					}
					var after string
					_ = w.db.QueryRowContext(ctx, `SELECT COALESCE(folder_id,'') FROM materials WHERE id=?`, id).Scan(&after)
					if after != before {
						t.Fatalf("step %d: MoveMaterials did not roll back: before=%q after=%q", step, before, after)
					}
				} else {
					_ = svc.MoveMaterials([]string{materialIDs[rng.Intn(len(materialIDs))]}, target)
				}
			}
		case 4:
			if len(folderIDs) > 0 {
				_ = svc.SoftDeleteFolder(folderIDs[rng.Intn(len(folderIDs))])
			}
		case 5:
			if len(folderIDs) > 0 {
				_ = svc.RestoreFolder(folderIDs[rng.Intn(len(folderIDs))])
			}
		case 6:
			if len(materialIDs) > 0 {
				_ = svc.RestoreMaterial(materialIDs[rng.Intn(len(materialIDs))])
			}
		}
		checkInvariants(step)
	}
}
