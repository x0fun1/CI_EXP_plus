package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestFFmpegArchiveAcceptsDotSlashRootAndRejectsTraversal(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	entries := []struct {
		name string
		dir  bool
		body []byte
	}{
		{name: "./", dir: true},
		{name: "./bin/", dir: true},
		{name: "./bin/ffmpeg", body: []byte("fake-ffmpeg")},
		{name: "./bin/ffprobe", body: []byte("fake-ffprobe")},
	}
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.dir {
			hdr.Typeflag = tar.TypeDir
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	archivePath := filepath.Join(dir, "ffmpeg.tar.gz")
	if err := os.WriteFile(archivePath, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	stageDir := filepath.Join(dir, "stage")
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := extractFFmpegExecutables(context.Background(), f, root, "tar.gz", "darwin"); err != nil {
		t.Fatalf("standard ./ tar.gz archive was rejected: %v", err)
	}
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := os.Stat(filepath.Join(stageDir, bin)); err != nil {
			t.Fatalf("expected extracted %s: %v", bin, err)
		}
	}
}

func TestPropertyFFmpegArchiveExtractionPathSafety(t *testing.T) {
	rng := rand.New(rand.NewSource(2026120706))
	malicious := []string{
		"../ffmpeg",
		"a/../../ffmpeg",
		"/etc/ffmpeg",
		"bin\\ffmpeg",
		"C:ffmpeg",
		"bin/ffmpeg\x00.txt",
		"dir /ffmpeg",
		"dir./ffmpeg",
	}
	for i, bad := range malicious {
		if _, err := ffmpegArchiveName(bad, false); err == nil {
			t.Fatalf("case %d: malicious path %q was accepted", i, bad)
		}
	}
	for _, validDir := range []string{".", "./", "bin/", "./bin/", "pkg/sub/"} {
		if _, err := ffmpegArchiveName(validDir, true); err != nil {
			t.Fatalf("valid dir entry %q was rejected: %v", validDir, err)
		}
	}

	for trial := range 60 {
		var zbuf bytes.Buffer
		zw := zip.NewWriter(&zbuf)
		mode := rng.Intn(4)
		prefix := []string{"", "./", "ffmpeg-v9/bin/", "./pkg/"}[rng.Intn(4)]
		addEntry := func(name string, body []byte) {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(body); err != nil {
				t.Fatal(err)
			}
		}
		switch mode {
		case 0:
			addEntry(prefix+"ffmpeg.exe", []byte("ff"))
			addEntry(prefix+"ffprobe.exe", []byte("fp"))
			addEntry(prefix+"README.txt", []byte("ignored"))
		case 1:
			addEntry(prefix+"ffmpeg.exe", []byte("ff"))
		case 2:
			addEntry(prefix+"ffmpeg.exe", []byte("ff"))
			addEntry("other/ffmpeg.exe", []byte("ff2"))
			addEntry(prefix+"ffprobe.exe", []byte("fp"))
		case 3:
			addEntry(malicious[rng.Intn(len(malicious))], []byte("evil"))
			addEntry(prefix+"ffmpeg.exe", []byte("ff"))
			addEntry(prefix+"ffprobe.exe", []byte("fp"))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		zpath := filepath.Join(dir, "a.zip")
		if err := os.WriteFile(zpath, zbuf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		stage := filepath.Join(dir, "stage")
		if err := os.MkdirAll(stage, 0700); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(stage)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(zpath)
		if err != nil {
			root.Close()
			t.Fatal(err)
		}
		err = extractFFmpegExecutables(context.Background(), f, root, "zip", "windows")
		f.Close()
		root.Close()
		if mode == 0 && err != nil {
			t.Fatalf("trial %d valid zip failed: %v", trial, err)
		}
		if mode != 0 && err == nil {
			t.Fatalf("trial %d invalid zip (mode=%d) succeeded unexpectedly", trial, mode)
		}
	}
}
