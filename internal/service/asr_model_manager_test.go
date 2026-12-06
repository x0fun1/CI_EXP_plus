package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testASRManager(t *testing.T, packages ...asrPackage) *ASRModelManager {
	t.Helper()
	m := NewASRModelManager(testWorkspace(t, t.TempDir()))
	m.packages = packages
	t.Cleanup(m.close)
	return m
}

func asrTestArtifact(url, name string, data []byte) asrDownloadFile {
	return asrDownloadFile{Name: name, DefaultURL: url, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
}

func testZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for name, content := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func asrTestServer(t *testing.T, resources map[string][]byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if data, ok := resources[r.URL.Path]; ok {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			_, _ = w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestASRInstallSelectAndDeleteModels(t *testing.T) {
	weight := []byte("weights")
	runtime := testZip(t, map[string]string{
		"runtime-release/llama-server.exe": "server",
		"runtime-release/ggml-cpu-x64.dll": "cpu dll",
		"runtime-release/ignored.txt":      "omitted",
	})
	server := asrTestServer(t, map[string][]byte{"/weights": weight, "/runtime": runtime})
	direct := asrTestArtifact(server.URL+"/weights", "weights.gguf", weight)
	archive := asrTestArtifact(server.URL+"/runtime", "runtime.zip", runtime)
	archive.Archive = "zip"
	archive.Prefix = "runtime"
	archive.Contents = []string{"llama-server.exe", "ggml-*.dll", "optional.dll"}
	pkg := asrPackage{ID: "test-model", Files: []asrDownloadFile{direct, archive}, Required: []string{"weights.gguf", "runtime/llama-server.exe", "runtime/ggml-cpu-x64.dll"}}
	alternative := asrPackage{ID: "alternative", Files: []asrDownloadFile{direct}, Required: []string{"weights.gguf"}}
	m := testASRManager(t, pkg, alternative)
	if _, _, err := m.acquireActive(); !errors.Is(err, errNoActiveASRModel) {
		t.Fatalf("new workspace active selection: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(m.w.root, "models")); err != nil || len(entries) != 0 {
		t.Fatalf("portable models directory should start empty: %v, %v", entries, err)
	}
	if err := m.DownloadAndEnableASRModel(pkg.ID, "default"); err != nil {
		t.Fatal(err)
	}
	active, release, err := m.acquireActive()
	if err != nil || active.ID != pkg.ID || !active.IsActive || active.Status != "ready" {
		t.Fatalf("active model: %+v, %v", active, err)
	}
	if got, err := os.ReadFile(filepath.Join(active.ModelDir, "runtime", "ggml-cpu-x64.dll")); err != nil || string(got) != "cpu dll" {
		t.Fatalf("glob installation: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(active.ModelDir, "runtime", "ignored.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlisted archive file was installed: %v", err)
	}
	if err := m.DownloadAndEnableASRModel(alternative.ID, "default"); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteASRModel(pkg.ID); err == nil {
		t.Fatal("deleted the former active model while a review held a lease")
	}
	release()
	release()
	if err := m.DeleteASRModel(pkg.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(active.ModelDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted model directory is still present: %v", err)
	}
	reopened := NewASRModelManager(m.w)
	t.Cleanup(reopened.close)
	reopened.packages = m.packages
	current, release, err := reopened.acquireActive()
	if err != nil || current.ID != alternative.ID {
		t.Fatalf("saved selection was not restored: %+v, %v", current, err)
	}
	release()
	if err := reopened.DeleteASRModel(alternative.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.acquireActive(); !errors.Is(err, errNoActiveASRModel) {
		t.Fatalf("deleting the active model left a selection: %v", err)
	}
}

func TestASRManagerRespectsResidentEngineLease(t *testing.T) {
	weights := []byte("validated weights")
	server := asrTestServer(t, map[string][]byte{"/weights": weights})
	artifact := asrTestArtifact(server.URL+"/weights", "weights.bin", weights)
	a := asrPackage{ID: "a", Files: []asrDownloadFile{artifact}, Required: []string{artifact.Name}}
	b := a
	b.ID = "b"
	w := testWorkspace(t, t.TempDir())
	m, review := w.models, w.review
	m.packages = []asrPackage{a, b}
	for _, pkg := range []asrPackage{b, a} {
		if err := m.DownloadAndEnableASRModel(pkg.ID, "default"); err != nil {
			t.Fatal(err)
		}
	}
	var closed []string
	review.newEngine = func(_ context.Context, id string) (ASREngine, error) {
		return testReviewEngine{close: func() {
			// Closing the worker must precede any directory rename or removal.
			if _, err := os.Stat(filepath.Join(w.root, "models", id, artifact.Name)); err != nil {
				t.Errorf("model %s was moved before its engine closed: %v", id, err)
			}
			closed = append(closed, id)
		}}, nil
	}
	borrow := func(id string) *residentASR {
		t.Helper()
		info, release, err := m.acquireActive()
		if err != nil {
			t.Fatal(err)
		}
		if info.ID != id {
			release()
			t.Fatalf("active model %s, want %s", info.ID, id)
		}
		item, err := review.borrowEngine(w.ctx, info, release)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	first := borrow(a.ID)
	if err := m.DownloadAndEnableASRModel(a.ID, "default"); err != nil {
		t.Fatalf("activate ready weights during a review: %v", err)
	}
	if err := m.SetActiveASRModel(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteASRModel(a.ID); err == nil || len(closed) != 0 {
		t.Fatalf("a busy engine must survive selection and reject deletion: %v, closed=%v", err, closed)
	}
	review.returnEngine(first, true)
	if err := m.DeleteASRModel(a.ID); err != nil || strings.Join(closed, ",") != "a" {
		t.Fatalf("the former selection should retire before deletion: %v, closed=%v", err, closed)
	}

	idle := borrow(b.ID)
	review.returnEngine(idle, true)
	path := filepath.Join(idle.info.ModelDir, artifact.Name)
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.DownloadAndEnableASRModel(b.ID, "default"); err != nil {
		t.Fatalf("repair a model once the idle engine releases its lease: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, weights) || strings.Join(closed, ",") != "a,b" {
		t.Fatalf("repaired model: %q, closed=%v, err=%v", got, closed, err)
	}
	review.returnEngine(borrow(b.ID), true)
	if err := m.DeleteASRModel(b.ID); err != nil || strings.Join(closed, ",") != "a,b,b" {
		t.Fatalf("delete an idle model: %v, closed=%v", err, closed)
	}
	assertASRModelsDirEmpty(t, m)
}

func TestASRInstallTarBzipAndAlternateMirrorManifest(t *testing.T) {
	// A small tar.bz2 with bundle/model.int8.onnx, bundle/tokens.txt and an auxiliary file.
	const archiveBase64 = "QlpoOTFBWSZTWe+hq3QAAKpdgMqCQAH3wAAR/u/ewGgIMAC5bDRQDQAAAA0yaBpJpkGIAAAAGgilJpoYmhpo0NDQGgP3vAocRDGBALdMgporMGtoHWSVNDlUSAYCm+rtbVpvbGcQnYFd910quiyZ4WxBJISpi0jDuVkBP1tAjA9xZQSlFcTZ5rZgsLCloTomUOIJnb3xJEDXwsShtQYl0brKE6TIMouQg7wEkXSg0mkjIUnFEP4u5IpwoSHfQ1bo"
	archive, err := base64.StdEncoding.DecodeString(archiveBase64)
	if err != nil {
		t.Fatal(err)
	}
	weights, tokens := []byte("mirror weights"), []byte("mirror tokens")
	server := asrTestServer(t, map[string][]byte{"/sense.tar.bz2": archive, "/weights": weights, "/tokens": tokens})
	a := asrTestArtifact(server.URL+"/sense.tar.bz2", "sense.tar.bz2", archive)
	a.Archive = "tar.bz2"
	a.Contents = []string{"model.int8.onnx", "tokens.txt"}
	pkg := asrPackage{
		ID: "test-model", Files: []asrDownloadFile{a}, Required: a.Contents,
		MirrorFiles: []asrDownloadFile{
			asrTestArtifact(server.URL+"/weights", "model.int8.onnx", weights),
			asrTestArtifact(server.URL+"/tokens", "tokens.txt", tokens),
		},
	}
	for _, source := range []string{"default", "mirror"} {
		t.Run(source, func(t *testing.T) {
			m := testASRManager(t, pkg)
			if err := m.DownloadAndEnableASRModel(pkg.ID, source); err != nil {
				t.Fatal(err)
			}
			want := "onnx weights"
			if source == "mirror" {
				want = string(weights)
			}
			path := filepath.Join(m.w.root, "models", pkg.ID, "model.int8.onnx")
			if installed, err := os.ReadFile(path); err != nil || string(installed) != want {
				t.Fatalf("installed contents: %q, %v", installed, err)
			}
		})
	}
}

func TestASRInstallTarGzipRuntimeLibraryAliases(t *testing.T) {
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	tarWriter := tar.NewWriter(compressed)
	for _, h := range []tar.Header{
		{Name: "release/llama-server", Mode: 0755, Size: 6},
		{Name: "release/libllama.so.1.1.1", Mode: 0644, Size: 6},
		{Name: "release/libllama.so", Typeflag: tar.TypeSymlink, Linkname: "libllama.so.1"},
		{Name: "release/libllama.so.1", Typeflag: tar.TypeSymlink, Linkname: "libllama.so.1.1.1"},
	} {
		if err := tarWriter.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size != 0 {
			if _, err := tarWriter.Write([]byte("binary")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(tarWriter.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}
	data := archive.Bytes()
	server := asrTestServer(t, map[string][]byte{"/archive": data})
	file := asrTestArtifact(server.URL+"/archive", "runtime.tar.gz", data)
	file.Archive, file.Prefix, file.Contents = "tar.gz", "runtime", []string{"llama-server", "libllama.so*"}
	pkg := asrPackage{ID: "test-model", Files: []asrDownloadFile{file}, Required: []string{"runtime/llama-server", "runtime/libllama.so.1"}}
	m := testASRManager(t, pkg)
	if err := m.DownloadAndEnableASRModel(pkg.ID, "default"); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(m.w.root, "models", pkg.ID, "runtime")
	full, err := os.Lstat(filepath.Join(directory, "libllama.so.1.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"libllama.so.1", "libllama.so"} {
		alias, err := os.Lstat(filepath.Join(directory, name))
		if err != nil || !alias.Mode().IsRegular() || !os.SameFile(full, alias) {
			t.Fatalf("runtime alias %s: %v", name, err)
		}
	}
}

func TestASRInstallRejectsInvalidPackages(t *testing.T) {
	data := testZip(t, map[string]string{"../outside.txt": "traversal", "weights.bin": "weights"})
	server := asrTestServer(t, map[string][]byte{"/invalid": data})
	archive := asrTestArtifact(server.URL+"/invalid", "package.zip", data)
	archive.Archive, archive.Contents = "zip", []string{"weights.bin"}
	badChecksum := archive
	badChecksum.SHA256 = strings.Repeat("0", 64)
	wrongSize := archive
	wrongSize.Size++
	missing := asrTestArtifact(server.URL+"/invalid", "weights.bin", data)
	for name, artifact := range map[string]asrDownloadFile{"traversal": archive, "checksum": badChecksum, "size": wrongSize, "required": missing} {
		t.Run(name, func(t *testing.T) {
			pkg := asrPackage{ID: "test-model", Files: []asrDownloadFile{artifact}, Required: []string{"weights.bin", "tokens.txt"}}
			m := testASRManager(t, pkg)
			if err := m.DownloadAndEnableASRModel(pkg.ID, "default"); err == nil {
				t.Fatal("installed an invalid model package")
			}
			list, err := m.ListASRModels()
			if err != nil || len(list) != 1 || list[0].Status != "error" || list[0].IsActive {
				t.Fatalf("failed model state: %+v, %v", list, err)
			}
			assertASRModelsDirEmpty(t, m)
		})
	}
}

func TestASRDownloadCancellationDiscardsTemporaryFiles(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "32768")
		_, _ = w.Write(bytes.Repeat([]byte{1}, 16384))
		http.NewResponseController(w).Flush()
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	contents := bytes.Repeat([]byte{1}, 32768)
	pkg := asrPackage{ID: "test-model", Files: []asrDownloadFile{asrTestArtifact(server.URL, "weights.bin", contents)}, Required: []string{"weights.bin"}}
	m := testASRManager(t, pkg)
	finished := make(chan error, 1)
	go func() { finished <- m.DownloadAndEnableASRModel(pkg.ID, "default") }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download did not reach the test server")
	}
	list, err := m.ListASRModels()
	if err != nil || list[0].Status != "downloading" || list[0].Progress == nil || list[0].Progress.TotalBytes != 32768 {
		t.Fatalf("download progress: %+v, %v", list, err)
	}
	if err := m.DownloadAndEnableASRModel(pkg.ID, "default"); err == nil {
		t.Fatal("started a second download of the same model")
	}
	if err := m.CancelASRModelDownload(pkg.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not interrupt the download")
	}
	assertASRModelsDirEmpty(t, m)
	list, err = m.ListASRModels()
	if err != nil || list[0].Status != "not_installed" || list[0].Progress != nil {
		t.Fatalf("cancelled model state: %+v, %v", list, err)
	}
}

func TestASRAdoptsLegacySenseVoiceWithoutRemovingSource(t *testing.T) {
	pkg := asrPackage{ID: "sense-voice-small", Required: []string{"model.int8.onnx", "tokens.txt"}}
	m := testASRManager(t, pkg)
	source := t.TempDir()
	for _, name := range []string{"model.onnx", "tokens.txt"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := json.Marshal(map[string]string{"senseVoiceDirectory": source})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.w.root, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.DownloadAndEnableASRModel(pkg.ID, "default"); err != nil {
		t.Fatal(err)
	}
	info, release, err := m.acquireActive()
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(info.ModelDir, "model.onnx")); err != nil || string(data) != "model.onnx" {
		t.Fatalf("adopted model: %q, %v", data, err)
	}
	release()
	if err := m.DeleteASRModel(pkg.ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "model.onnx")); err != nil || string(data) != "model.onnx" {
		t.Fatalf("the unmanaged model was changed: %q, %v", data, err)
	}
}

func assertASRModelsDirEmpty(t *testing.T, m *ASRModelManager) {
	t.Helper()
	if entries, err := os.ReadDir(filepath.Join(m.w.root, "models")); err != nil || len(entries) != 0 {
		t.Fatalf("leftover model files: %v, %v", entries, err)
	}
}
