package media

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestToolPrefersManagedDirectoryThenFallsBackToPath(t *testing.T) {
	managed := t.TempDir()
	pathDirectory := t.TempDir()
	ffmpegName, ffprobeName := "ffmpeg", "ffprobe"
	if runtime.GOOS == "windows" {
		ffmpegName += ".exe"
		ffprobeName += ".exe"
	}
	managedFFmpeg := filepath.Join(managed, ffmpegName)
	pathFFmpeg := filepath.Join(pathDirectory, ffmpegName)
	pathFFprobe := filepath.Join(pathDirectory, ffprobeName)
	for _, path := range []string{managedFFmpeg, pathFFmpeg, pathFFprobe} {
		if err := os.WriteFile(path, []byte("test executable"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	previousPath := os.Getenv("PATH")
	if err := os.Setenv("PATH", pathDirectory); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Setenv("PATH", previousPath)
		SetManagedToolDirectory("")
	})
	SetManagedToolDirectory(managed)
	got, err := Tool("ffmpeg")
	if err != nil || got != managedFFmpeg {
		t.Fatalf("managed tool = %q, %v; want %q", got, err, managedFFmpeg)
	}
	got, err = Tool("ffprobe")
	if err != nil || got != pathFFprobe {
		t.Fatalf("PATH fallback = %q, %v; want %q", got, err, pathFFprobe)
	}
	if _, err := Tool("ffplay"); err == nil || !strings.Contains(err.Error(), "不支持的媒体工具") {
		t.Fatalf("unexpected unsupported-tool error: %v", err)
	}
}

func TestToolReturnsActionableMessageWhenMissing(t *testing.T) {
	previousPath := os.Getenv("PATH")
	if err := os.Setenv("PATH", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	SetManagedToolDirectory(t.TempDir())
	t.Cleanup(func() {
		_ = os.Setenv("PATH", previousPath)
		SetManagedToolDirectory("")
	})
	if _, err := Tool("ffmpeg"); err == nil || !strings.Contains(err.Error(), "[FFMPEG_MISSING]") || !strings.Contains(err.Error(), "运行依赖") {
		t.Fatalf("missing ffmpeg error is not actionable: %v", err)
	}
}
