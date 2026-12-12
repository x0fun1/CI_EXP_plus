package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Info struct {
	Type       string
	DurationMs int64
}

var managedToolDirectory atomic.Value

func init() { managedToolDirectory.Store("") }

// SetManagedToolDirectory configures the application's writable bin directory.
// The value is read for every command so a successful download is usable at once.
func SetManagedToolDirectory(directory string) {
	managedToolDirectory.Store(directory)
}

func Command(ctx context.Context, binary string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	hideConsole(cmd)
	return cmd
}

func Tool(name string) (string, error) {
	if name != "ffmpeg" && name != "ffprobe" {
		return "", fmt.Errorf("不支持的媒体工具 %q", name)
	}
	tool := name
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	if directory, ok := managedToolDirectory.Load().(string); ok && directory != "" {
		if local := filepath.Join(directory, tool); regularExecutable(local) {
			return local, nil
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("[FFMPEG_MISSING] 找不到 %s。请前往设置 → 运行依赖，一键下载 FFmpeg 与 FFprobe", name)
}

func regularExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func Run(ctx context.Context, tool string, args ...string) ([]byte, error) {
	binary, err := Tool(tool)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd := Command(ctx, binary, args...)
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, processError(ctx, tool, err, stderr.String())
	}
	return output, nil
}

func processError(ctx context.Context, tool string, err error, details string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", tool, ctx.Err())
	}
	details = strings.TrimSpace(details)
	if len(details) > 1200 {
		details = details[len(details)-1200:]
	}
	if details == "" {
		return fmt.Errorf("%s: %w", tool, err)
	}
	return fmt.Errorf("%s: %s", tool, strings.ToValidUTF8(details, "�"))
}

func Probe(ctx context.Context, path string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	data, err := Run(ctx, "ffprobe", "-v", "error", "-show_entries",
		"format=duration:stream=codec_type,duration:stream_disposition=attached_pic", "-of", "json", path)
	if err != nil {
		return Info{}, err
	}
	var probe struct {
		Format  struct{ Duration string } `json:"format"`
		Streams []struct {
			Type        string `json:"codec_type"`
			Duration    string `json:"duration"`
			Disposition struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return Info{}, fmt.Errorf("解析媒体信息: %w", err)
	}
	hasAudio, hasVideo := false, false
	var streamDuration float64
	for _, stream := range probe.Streams {
		if stream.Type == "video" && stream.Disposition.AttachedPic == 0 {
			hasVideo = true
		} else if stream.Type == "audio" {
			hasAudio = true
		}
		seconds, _ := strconv.ParseFloat(stream.Duration, 64)
		if !math.IsInf(seconds, 0) && !math.IsNaN(seconds) && seconds > streamDuration {
			streamDuration = seconds
		}
	}
	if !hasAudio {
		return Info{}, errors.New("媒体文件没有音轨")
	}
	seconds, _ := strconv.ParseFloat(probe.Format.Duration, 64)
	if seconds <= 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) {
		seconds = streamDuration
	}
	if seconds < 0.001 || seconds >= math.MaxInt64/1000 {
		return Info{}, errors.New("无法读取媒体时长")
	}
	info := Info{Type: "audio", DurationMs: int64(math.Round(seconds * 1000))}
	if hasVideo {
		info.Type = "video"
	}
	return info, nil
}

func seconds(ms int64) string {
	return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64)
}

// Peaks streams downsampled PCM into fixed-size buckets so large inputs never have
// to be decoded into memory by the desktop webview or the Go process.
func Peaks(ctx context.Context, input string, durationMs int64, buckets int) ([]float32, error) {
	if durationMs <= 0 || buckets <= 0 {
		return nil, errors.New("波形参数无效")
	}
	binary, err := Tool("ffmpeg")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr bytes.Buffer
	cmd := Command(ctx, binary, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", input,
		"-map", "0:a:0", "-ac", "1", "-ar", "4000", "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out := make([]float32, 2*buckets)
	samples := float64(durationMs) * 4
	buffer := make([]byte, 16384)
	var index int64
	var readErr error
	for {
		n, err := io.ReadFull(pipe, buffer)
		for i := 0; i+1 < n; i += 2 {
			bucket := max(0, min(buckets-1, int(float64(index)*float64(buckets)/samples))) * 2
			value := float32(int16(uint16(buffer[i])|uint16(buffer[i+1])<<8)) / 32768
			out[bucket] = max(out[bucket], value)
			out[bucket+1] = min(out[bucket+1], value)
			index++
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				readErr = err
				cancel()
			}
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		return nil, processError(ctx, "ffmpeg", err, stderr.String())
	}
	if readErr != nil {
		return nil, readErr
	}
	if index == 0 {
		return nil, errors.New("音轨没有可读取的样本")
	}
	return out, nil
}

func Compatible(ctx context.Context, source, mediaType, destination string) error {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", source, "-map", "0:a:0"}
	if mediaType == "video" {
		args = append(args, "-map", "0:V:0", "-c:v", "libx264", "-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2",
			"-pix_fmt", "yuv420p", "-preset", "veryfast", "-c:a", "aac", "-movflags", "+faststart", "-f", "mp4")
	} else {
		args = append(args, "-vn", "-c:a", "libmp3lame", "-q:a", "2", "-f", "mp3")
	}
	_, err := Run(ctx, "ffmpeg", append(args, destination)...)
	return err
}
