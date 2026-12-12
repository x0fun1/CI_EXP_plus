package service

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"ci-trainer/internal/media"
)

// Generate only local fixtures. Some optional codecs may be absent from a
// developer's FFmpeg build; the base set must work in every package.
func TestCommonMediaImportAndPlayback(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	lib, studio := NewMaterialService(w), NewSessionService(w)
	for _, item := range []struct {
		ext, codec      string
		video, optional bool
	}{
		{"mp3", "libmp3lame", false, false}, {"WAV", "pcm_s16le", false, false}, {"m4a", "aac", false, false},
		{"flac", "flac", false, false}, {"aiff", "pcm_s16be", false, false}, {"wma", "wmav2", false, false},
		{"aac", "aac", false, false}, {"ogg", "libvorbis", false, true}, {"opus", "libopus", false, true},
		{"mp4", "aac", true, false}, {"m4v", "aac", true, false}, {"mov", "aac", true, false}, {"mkv", "aac", true, false},
		{"avi", "libmp3lame", true, false}, {"wmv", "wmav2", true, false}, {"mpeg", "mp2", true, false},
		{"ts", "aac", true, false}, {"webm", "libopus", true, true}, {"flv", "libmp3lame", true, false},
	} {
		t.Run(item.ext, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "口译 练习."+item.ext)
			args := []string{"-v", "error", "-nostdin", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=0.6"}
			kind := "audio"
			if item.video {
				kind = "video"
				codec := "libx264"
				switch item.ext {
				case "wmv":
					codec = "wmv2"
				case "avi":
					codec = "mpeg4"
				case "mpeg":
					codec = "mpeg1video"
				case "webm":
					codec = "libvpx-vp9"
				}
				args = append(args, "-f", "lavfi", "-i", "color=c=blue:s=96x64:r=25:d=0.6", "-map", "1:v:0", "-map", "0:a:0", "-c:v", codec)
			}
			if _, err := media.Run(w.ctx, "ffmpeg", append(args, "-c:a", item.codec, src)...); err != nil {
				if item.optional {
					t.Skip(err)
				}
				t.Fatal(err)
			}
			m, err := lib.ImportMaterial(src, "")
			if err != nil || m.MediaType != kind || m.DurationMs <= 0 {
				t.Fatalf("import %+v, %v", m, err)
			}
			original, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			managed, err := os.ReadFile(m.MediaPath)
			if err != nil || !bytes.Equal(original, managed) {
				t.Fatal("import changed original media", err)
			}
			session, err := studio.CreateSessionFromMaterial(m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := studio.CompatibleSource(session.ID); err != nil {
				t.Fatal(err)
			}
			preview, err := media.Probe(w.ctx, filepath.Join(w.sessionDir(session.ID), previewName(kind)))
			if err != nil || preview.Type != kind || preview.DurationMs <= 0 {
				t.Fatalf("preview %+v %v", preview, err)
			}
		})
	}
}
