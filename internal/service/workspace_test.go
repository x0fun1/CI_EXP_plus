package service

import (
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testWorkspace(t *testing.T, path string) *Workspace {
	t.Helper()
	w, err := OpenWorkspace(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w
}

func TestWorkspaceConfigPersistence(t *testing.T) {
	root := filepath.Join(t.TempDir(), "配置 数据")
	w := testWorkspace(t, root)
	var journal string
	if err := w.db.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("journal_mode=%q, err=%v", journal, err)
	}
	config := NewConfigService(w)
	templates, err := config.ListPromptTemplates()
	if err != nil || len(templates) != 2 || templates[0].Name != "CATTI 二口标准" || !templates[0].IsDefault {
		t.Fatalf("seeded templates: %+v, %v", templates, err)
	}
	if err := config.DeletePromptTemplate(templates[0].ID); err != nil {
		t.Fatal(err)
	}
	reopened := testWorkspace(t, root)
	config = NewConfigService(reopened)
	templates, err = config.ListPromptTemplates()
	if err != nil || len(templates) != 1 {
		t.Fatalf("a deleted template was reseeded: %+v, %v", templates, err)
	}
	p := model.LLMProfile{Name: "One", Protocol: "openai", BaseURL: "http://localhost:1234/v1", ModelName: "local",
		APIKey: "local-integration-test-secret", MaxContextTokens: 8192, MaxOutputTokens: 2048, IsDefault: true}
	first, err := config.SaveLLMProfile(p)
	if err != nil {
		t.Fatal(err)
	}
	p.Name = "Two"
	second, err := config.SaveLLMProfile(p)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := config.ListLLMProfiles()
	if err != nil || len(listed) != 2 || listed[0].ID != second.ID || !listed[0].IsDefault || listed[1].IsDefault || listed[0].APIKey != "" {
		t.Fatalf("profile list or default state invalid: %v", err)
	}
	var ciphertext string
	if err := reopened.db.QueryRow(`SELECT api_key FROM llm_profiles WHERE id=?`, first.ID).Scan(&ciphertext); err != nil || !strings.HasPrefix(ciphertext, keyPrefix) || strings.Contains(ciphertext, p.APIKey) {
		t.Fatalf("API Key was not encrypted: %v", err)
	}
	item, err := config.GetLLMProfile(first.ID)
	if err != nil || item.APIKey != p.APIKey {
		t.Fatalf("API Key did not round trip: %v", err)
	}
}

func TestPracticeRecordingStreamingAndExport(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := media.Tool(name); err != nil {
			t.Skip(err)
		}
	}
	parent := filepath.Join(t.TempDir(), "口译's project")
	w := testWorkspace(t, filepath.Join(parent, "data"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	source := filepath.Join(parent, "原始素材.wav")
	if _, err := media.Run(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i",
		"sine=frequency=700:sample_rate=16000:duration=1.6", "-c:a", "pcm_s16le", source); err != nil {
		t.Fatal(err)
	}
	if err := w.StartMedia(); err != nil {
		t.Fatal(err)
	}
	studio := NewSessionService(w)
	segments := NewSegmentService(w)
	session, err := studio.CreateSession(source)
	if err != nil || session.DurationMs != 1600 || session.MediaType != "audio" {
		t.Fatalf("import: %+v, %v", session, err)
	}
	if points, err := segments.SetCuePoints(session.ID, []int64{950, 700, 700}); err != nil || len(points) != 2 || points[0] != 700 {
		t.Fatalf("cue persistence: %v, %v", points, err)
	}
	if _, err := segments.SetCuePoints(session.ID, []int64{710}); err != nil {
		t.Fatal(err)
	}
	if points, err := segments.GetCuePoints(session.ID); err != nil || len(points) != 1 || points[0] != 710 {
		t.Fatalf("cue update: %v, %v", points, err)
	}
	library := NewMaterialService(w)
	listing, err := library.ListMaterialsAndFolders("")
	if err != nil || len(listing.Materials) != 1 || listing.Materials[0].MediaPath != session.MediaPath || session.MediaPath == source {
		t.Fatalf("quick practice did not use a managed copy: %+v, %v", listing, err)
	}
	material := listing.Materials[0]
	folder, err := library.CreateFolder("练习素材")
	if err != nil {
		t.Fatal(err)
	}
	if err := library.MoveMaterialToFolder(material.ID, folder.ID); err != nil {
		t.Fatal(err)
	}
	if err := library.SoftDeleteFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.CreateSessionFromMaterial(material.ID); err == nil {
		t.Fatal("started a new practice from a trashed material")
	}
	if _, err := studio.SourceURL(session.ID); err != nil {
		t.Fatalf("trashed material must still play in the original practice: %v", err)
	}
	if err := library.RestoreFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	if points, err := segments.GetCuePoints(session.ID); err != nil || len(points) != 1 || points[0] != 710 {
		t.Fatalf("existing practice lost its cue points: %v, %v", points, err)
	}
	peaks, err := studio.Waveform(session.ID)
	if err != nil || len(peaks) != 8000 || peaks[10] <= 0 {
		t.Fatalf("waveform: %d samples, %v", len(peaks), err)
	}
	wav, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(wav)
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			first, err := segments.SaveRecording(session.ID, 0, 700, encoded)
			if err != nil || first.SeqIndex != 1 {
				t.Errorf("concurrent save: %+v, %v", first, err)
			}
		})
	}
	group.Wait()
	if _, err := segments.SaveRecording(session.ID, 600, 800, encoded); err == nil {
		t.Fatal("an overlapping source interval was saved")
	}
	second, err := segments.SaveRecording(session.ID, 700, session.DurationMs, encoded)
	if err != nil || second.SeqIndex != 2 || filepath.Base(second.TargetAudioPath) != "seg_002.wav" {
		t.Fatalf("second recording: %+v, %v", second, err)
	}
	state, err := studio.GetSession(session.ID)
	if err != nil || state.Status != "completed" {
		t.Fatalf("completion was not committed: %+v, %v", state, err)
	}
	url, err := studio.SourceURL(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=12-19")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusPartialContent || string(data) != string(wav[12:20]) {
		t.Fatalf("range response: %d, %v, %v", response.StatusCode, data, err)
	}
	list, err := segments.ListSegments(session.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("recording history: %d, %v", len(list), err)
	}
	for _, format := range []string{"wav", "mp3"} {
		destination := filepath.Join(parent, "导出的译文."+format)
		if err := NewExportService(w).writeAudio(destination, format, list); err != nil {
			t.Fatal(err)
		}
		info, err := media.Probe(ctx, destination)
		if err != nil || info.DurationMs < 3200 || info.DurationMs > 3350 {
			t.Fatalf("export %s: %+v, %v", format, info, err)
		}
	}
	if report := markdownReport(state, list); !strings.Contains(report, "00:00:00.700") || !strings.Contains(report, "## 片段 02") {
		t.Fatal("export does not contain both aligned segments")
	}
	if err := library.SoftDeleteMaterial(material.ID); err != nil {
		t.Fatal(err)
	}
	if err := library.PermanentDeleteMaterial(material.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := studio.SourceURL(session.ID); err == nil {
		t.Fatal("returned a playback URL after permanent deletion")
	}
	if list, err := segments.ListSegments(session.ID); err != nil || len(list) != 2 {
		t.Fatalf("permanent material deletion affected practice recordings: %v, %v", list, err)
	}
	if _, err := os.Stat(second.TargetAudioPath); err != nil {
		t.Fatalf("practice recording disappeared when purging the material: %v", err)
	}
	if err := studio.DeleteSession(session.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := segments.ListSegments(session.ID); err != nil || len(list) != 0 {
		t.Fatalf("session deletion did not cascade: %v, %v", list, err)
	}
	if _, err := os.Stat(second.TargetAudioPath); !os.IsNotExist(err) {
		t.Fatalf("recording still present after deletion: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source disappeared after deletion: %v", err)
	}
}
