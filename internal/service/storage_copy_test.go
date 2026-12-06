package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifiedStorageCopyPreservesTreeUntilCommit(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	archive := filepath.Join("回收站", "旧片段.wav")
	unknown := filepath.Join("手动归档", "notes.txt")
	storageTestWrite(t, source, "active.wav", "active recording")
	storageTestWrite(t, source, archive, "soft-deleted recording")
	storageTestWrite(t, source, unknown, "untracked text")
	if err := os.Mkdir(filepath.Join(source, "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	storageTestWrite(t, target, "unrelated.txt", "unrelated file")

	copied, err := copyVerifiedTree(t.Context(), source, target)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.close()
	if copied.bytes != int64(len("active recording"+"soft-deleted recording"+"untracked text")) {
		t.Fatalf("copied bytes = %d", copied.bytes)
	}
	for _, dir := range []string{source, target} {
		storageTestRead(t, dir, "active.wav", "active recording")
		storageTestRead(t, dir, archive, "soft-deleted recording")
		storageTestRead(t, dir, unknown, "untracked text")
		if !isDirectory(filepath.Join(dir, "空目录")) {
			t.Fatalf("missing empty directory in %q", dir)
		}
	}
	if err := copied.cleanSource(t.Context()); err != nil {
		t.Fatal(err)
	}
	storageTestEmpty(t, source)
	storageTestRead(t, target, archive, "soft-deleted recording")
	storageTestRead(t, target, "unrelated.txt", "unrelated file")
}

func TestVerifiedStorageCopyRollsBackCollision(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	first := filepath.Join("a", "recording.wav")
	storageTestWrite(t, source, first, "migrating")
	storageTestWrite(t, source, "z.wav", "source")
	storageTestWrite(t, target, "z.wav", "destination")
	if _, err := copyVerifiedTree(t.Context(), source, target); err == nil || !strings.Contains(err.Error(), "同名") {
		t.Fatalf("expected collision error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partially copied directory survived rollback: %v", err)
	}
	storageTestRead(t, source, first, "migrating")
	storageTestRead(t, source, "z.wav", "source")
	storageTestRead(t, target, "z.wav", "destination")
}

func TestVerifiedStorageCopyCleanupPreservesUnverifiedSources(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	changed := filepath.Join(source, "edited.txt")
	storageTestWrite(t, source, "edited.txt", "old data")
	storageTestWrite(t, source, "missing.txt", "target disappeared")
	storageTestWrite(t, source, "untouched.txt", "safe to remove")
	copied, err := copyVerifiedTree(t.Context(), source, target)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.close()
	before, err := os.Stat(changed)
	if err != nil {
		t.Fatal(err)
	}
	storageTestWrite(t, source, "edited.txt", "new data")
	if err := os.Chtimes(changed, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(target, "missing.txt")); err != nil {
		t.Fatal(err)
	}
	if err := copied.cleanSource(t.Context()); err == nil {
		t.Fatal("cleanup must report remaining source files")
	}
	storageTestRead(t, source, "edited.txt", "new data")
	storageTestRead(t, source, "missing.txt", "target disappeared")
	storageTestRead(t, target, "edited.txt", "old data")
	if _, err := os.Stat(filepath.Join(source, "untouched.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("verified source survived cleanup: %v", err)
	}
}

func TestVerifiedStorageCopyDoesNotFollowLinks(t *testing.T) {
	source, target, external := t.TempDir(), t.TempDir(), t.TempDir()
	storageTestWrite(t, source, filepath.Join("linked", "recording.wav"), "source")
	storageTestWrite(t, external, "keep.txt", "outside")
	if err := os.Symlink(external, filepath.Join(target, "linked")); err != nil {
		t.Skipf("cannot create symbolic links: %v", err)
	}
	if _, err := copyVerifiedTree(t.Context(), source, target); err == nil {
		t.Fatal("expected to reject a symlink in the destination tree")
	}
	if _, err := os.Stat(filepath.Join(external, "recording.wav")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("copied to path outside of library: %v", err)
	}
	if err := os.Symlink(external, filepath.Join(source, "external")); err != nil {
		t.Fatal(err)
	}
	if _, err := copyVerifiedTree(t.Context(), source, t.TempDir()); err == nil {
		t.Fatal("expected to reject a symlink in the source tree")
	}
	storageTestRead(t, external, "keep.txt", "outside")
}

func storageTestWrite(t *testing.T, root, path, data string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func storageTestRead(t *testing.T, root, path, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, path))
	if err != nil || string(got) != want {
		t.Fatalf("reading %q under %q: got %q, %v; want %q", path, root, got, err, want)
	}
}

func storageTestEmpty(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected an empty directory at %q, got %v, %v", path, entries, err)
	}
}
