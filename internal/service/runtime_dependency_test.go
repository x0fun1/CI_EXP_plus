package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"ci-trainer/internal/model"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedFFmpegAssetManifest(t *testing.T) {
	for _, asset := range pinnedFFmpegAssets {
		if asset.Size <= 0 || asset.Size > maxFFmpegArchiveBytes {
			t.Fatalf("invalid asset size for %s: %d", asset.Name, asset.Size)
		}
		digest, err := hex.DecodeString(asset.SHA256)
		if err != nil || len(digest) != sha256.Size {
			t.Fatalf("invalid SHA-256 for %s", asset.Name)
		}
		if !strings.HasPrefix(ffmpegReleaseBaseURL, "https://github.com/binmgr/ffmpeg/releases/download/v9.1/") {
			t.Fatalf("release URL is not pinned: %s", ffmpegReleaseBaseURL)
		}
	}
	for _, target := range []struct{ goos, goarch, name string }{
		{"windows", "amd64", "ffmpeg-windows-amd64.zip"},
		{"darwin", "amd64", "ffmpeg-darwin-amd64.tar.gz"},
		{"darwin", "arm64", "ffmpeg-darwin-arm64.tar.gz"},
	} {
		asset, ok := ffmpegAssetFor(target.goos, target.goarch)
		if !ok || asset.Name != target.name {
			t.Fatalf("asset for %s/%s = %#v, %v", target.goos, target.goarch, asset, ok)
		}
	}
	if _, ok := ffmpegAssetFor("linux", "amd64"); ok {
		t.Fatal("Linux should not be reported as an auto-download target")
	}
}

func TestExtractPinnedFFmpegZipExtractsOnlyExecutables(t *testing.T) {
	archive := writeTestZip(t, map[string]string{
		"release/ffmpeg.exe":  "ffmpeg binary",
		"release/ffprobe.exe": "ffprobe binary",
		"release/README.txt":  "unrelated text",
	})
	defer archive.Close()
	destinationDir := t.TempDir()
	destination, err := os.OpenRoot(destinationDir)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := extractFFmpegExecutables(context.Background(), archive, destination, "zip", "windows"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(destinationDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected only the two executables, got %v", entries)
	}
	for name, want := range map[string]string{"ffmpeg.exe": "ffmpeg binary", "ffprobe.exe": "ffprobe binary"} {
		data, err := destination.ReadFile(name)
		if err != nil || string(data) != want {
			t.Fatalf("read %s = %q, %v", name, data, err)
		}
	}
}

func TestExtractFFmpegArchivesRejectDuplicateMissingAndTraversal(t *testing.T) {
	for _, test := range []struct {
		name    string
		entries map[string]string
		want    string
	}{
		{name: "duplicate", entries: map[string]string{"ffmpeg.exe": "one", "other/ffmpeg.exe": "two", "ffprobe.exe": "probe"}, want: "重复文件"},
		{name: "missing", entries: map[string]string{"ffmpeg.exe": "one"}, want: "缺少 ffprobe.exe"},
		{name: "traversal", entries: map[string]string{"../../ffmpeg.exe": "one", "ffprobe.exe": "probe"}, want: "路径无效"},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive := writeTestZip(t, test.entries)
			defer archive.Close()
			destination, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer destination.Close()
			err = extractFFmpegExecutables(context.Background(), archive, destination, "zip", "windows")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q error, got %v", test.want, err)
			}
		})
	}
}

func TestExtractPinnedMacTarGZIncludesBothTools(t *testing.T) {
	archive := writeTestTarGzip(t, map[string]string{"ffmpeg": "mac ffmpeg", "ffprobe": "mac ffprobe", "README": "ignored"})
	defer archive.Close()
	destination, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := extractFFmpegExecutables(context.Background(), archive, destination, "tar.gz", "darwin"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"ffmpeg": "mac ffmpeg", "ffprobe": "mac ffprobe"} {
		data, err := destination.ReadFile(name)
		if err != nil || string(data) != want {
			t.Fatalf("read %s = %q, %v", name, data, err)
		}
	}
}

func TestDownloadFFmpegArchiveChecksDigestAndReportsProgress(t *testing.T) {
	body := []byte("pinned archive bytes")
	digest := sha256.Sum256(body)
	asset := ffmpegReleaseAsset{Name: "test.zip", Size: int64(len(body)), SHA256: hex.EncodeToString(digest[:])}
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		return testResponse(request, body), nil
	})}
	file, err := os.CreateTemp(t.TempDir(), "archive-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	var updates []int
	err = downloadFFmpegArchive(context.Background(), client, "https://release.test/asset", asset, file, func(progress model.RuntimeDependencyProgress) {
		updates = append(updates, int(progress.Percent))
	})
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) == 0 || updates[len(updates)-1] != 100 {
		t.Fatalf("terminal download progress was not emitted: %v", updates)
	}

	asset.SHA256 = strings.Repeat("0", sha256.Size*2)
	badFile, err := os.CreateTemp(t.TempDir(), "bad-archive-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	err = downloadFFmpegArchive(context.Background(), client, "https://release.test/asset", asset, badFile, func(model.RuntimeDependencyProgress) {})
	_ = badFile.Close()
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected digest mismatch, got %v", err)
	}
}

func TestDownloadFFmpegArchiveRejectsSizeMismatches(t *testing.T) {
	body := []byte("12345678")
	asset := ffmpegReleaseAsset{Name: "test.zip", Size: int64(len(body)), SHA256: strings.Repeat("0", sha256.Size*2)}
	for _, test := range []struct {
		name          string
		body          []byte
		contentLength int64
		want          string
	}{
		{name: "declared content length", body: body, contentLength: int64(len(body) - 1), want: "固定清单"},
		{name: "actual bytes", body: append(bytes.Clone(body), '!'), contentLength: -1, want: "字节数不符"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK, ContentLength: test.contentLength, Header: make(http.Header),
					Body: io.NopCloser(bytes.NewReader(test.body)), Request: request,
				}, nil
			})}
			file, err := os.CreateTemp(t.TempDir(), "archive-*.tmp")
			if err != nil {
				t.Fatal(err)
			}
			err = downloadFFmpegArchive(context.Background(), client, "https://release.test/asset", asset, file, func(model.RuntimeDependencyProgress) {})
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q size error, got %v", test.want, err)
			}
		})
	}
}

func TestDownloadFFmpegArchiveHonorsCancellation(t *testing.T) {
	started := make(chan struct{})
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK, ContentLength: 8192, Header: make(http.Header),
			Body: &cancelTestBody{ctx: request.Context(), started: started},
		}, nil
	})}
	asset := ffmpegReleaseAsset{Name: "cancel.zip", Size: 8192, SHA256: strings.Repeat("0", 64)}
	rootPath := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	service := &RuntimeDependencyService{
		w: &Workspace{root: rootPath, ctx: ctx}, client: client, baseURL: "https://release.test/",
	}
	job := &ffmpegInstallJob{}
	finished := make(chan error, 1)
	go func() { finished <- service.installFFmpeg(ctx, asset, job) }()
	<-started
	cancel()
	err := <-finished
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	entries, err := os.ReadDir(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("canceled install left staging files: %v", entries)
	}
}

func TestPromoteFFmpegDirectoryReplacesAsPair(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootPath, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "bin", "ffmpeg.exe"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	staging := ".ffmpeg-install-test"
	if err := os.Mkdir(filepath.Join(rootPath, staging), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"ffmpeg.exe": "new ffmpeg", "ffprobe.exe": "new ffprobe"} {
		if err := os.WriteFile(filepath.Join(rootPath, staging, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := promoteFFmpegDirectory(root, staging); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"ffmpeg.exe": "new ffmpeg", "ffprobe.exe": "new ffprobe"} {
		data, err := os.ReadFile(filepath.Join(rootPath, "bin", name))
		if err != nil || string(data) != want {
			t.Fatalf("read promoted %s = %q, %v", name, data, err)
		}
	}
}

func TestPromoteFFmpegDirectoryRollsBackOnMissingStaging(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootPath, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"ffmpeg.exe": "old ffmpeg", "ffprobe.exe": "old ffprobe"} {
		if err := os.WriteFile(filepath.Join(rootPath, "bin", name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := promoteFFmpegDirectory(root, ".missing-staging-directory"); err == nil || !strings.Contains(err.Error(), "安装 FFmpeg") {
		t.Fatalf("expected staging promotion failure after backup, got %v", err)
	}
	for name, want := range map[string]string{"ffmpeg.exe": "old ffmpeg", "ffprobe.exe": "old ffprobe"} {
		data, err := os.ReadFile(filepath.Join(rootPath, "bin", name))
		if err != nil || string(data) != want {
			t.Fatalf("rollback did not preserve %s: got %q, %v", name, data, err)
		}
	}
	entries, err := os.ReadDir(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "bin" {
		t.Fatalf("rollback left unexpected staging or backup entries: %v", entries)
	}
}

func TestParseRuntimeVersionRejectsEmptyVersion(t *testing.T) {
	for _, output := range []string{"ffmpeg version \n", "ffprobe version 9.1\n"} {
		if _, err := parseRuntimeVersion("ffmpeg", output); err == nil {
			t.Fatalf("invalid version output should be rejected: %q", output)
		}
	}
	if version, err := parseRuntimeVersion("ffprobe", "ffprobe version 9.1 Copyright\n"); err != nil || version != "9.1" {
		t.Fatalf("parse version = %q, %v", version, err)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type cancelTestBody struct {
	ctx     context.Context
	started chan<- struct{}
	wrote   bool
}

func (b *cancelTestBody) Read(data []byte) (int, error) {
	if !b.wrote {
		b.wrote = true
		n := copy(data, []byte("partial"))
		close(b.started)
		return n, nil
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (*cancelTestBody) Close() error { return nil }

func testResponse(request *http.Request, body []byte) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, ContentLength: int64(len(body)), Header: make(http.Header),
		Body: io.NopCloser(bytes.NewReader(body)), Request: request,
	}
}

func writeTestZip(t *testing.T, entries map[string]string) *os.File {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "archive-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, value := range entries {
		header := &zip.FileHeader{Name: name}
		header.SetMode(0644)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return file
}

func writeTestTarGzip(t *testing.T, entries map[string]string) *os.File {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "archive-*.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	compressed := gzip.NewWriter(file)
	writer := tar.NewWriter(compressed)
	for name, value := range entries {
		body := []byte(value)
		if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return file
}
