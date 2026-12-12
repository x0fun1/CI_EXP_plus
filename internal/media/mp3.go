package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A seekable output lets libmp3lame record encoder delay and end padding.
// An MP3 pipe or byte-concatenation would add a gap at each checkpoint.
func encodeMP3(ctx context.Context, dest string, input io.Reader, expected int64, args ...string) error {
	binary, err := Tool("ffmpeg")
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dest), ".encode-*.mp3")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if err := out.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	flags := []string{"-nostdin", "-v", "error", "-xerror", "-y"}
	flags = append(flags, args...)
	flags = append(flags, "-map", "0:a:0", "-vn", "-ar", strconv.Itoa(CaptureRate), "-c:a", "libmp3lame", "-b:a", "256k", "-write_xing", "1", "-id3v2_version", "0", "-f", "mp3", out.Name())
	cmd := Command(ctx, binary, flags...)
	var stderr logTail
	cmd.Stdin, cmd.Stderr, cmd.WaitDelay = input, &stderr, 3*time.Second
	if err := cmd.Run(); err != nil {
		return processError(ctx, "ffmpeg", err, string(stderr))
	}
	file, err := os.OpenFile(out.Name(), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	samples, err := EncodedSamples(file)
	if err == nil && expected > 0 && samples != expected {
		err = fmt.Errorf("MP3 合并后时长不匹配，预期 %d 个采样，实际 %d 个采样", expected, samples)
	}
	if err := errors.Join(err, file.Sync(), file.Close(), ctx.Err()); err != nil {
		return err
	}
	return os.Rename(out.Name(), dest)
}

// Only for files produced above, never for imported MP3s. MPEG-1 Layer III
// at 256 kbps/48 kHz has 768-byte frames. Read the Xing/Info gapless metadata
// instead of counting padding as extra speech, without decoding an entire file.
func EncodedSamples(f *os.File) (int64, error) {
	var header [192]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return 0, err
	}
	stat, err := f.Stat()
	if err != nil {
		return 0, err
	}
	offset := 36
	if header[3]>>6 == 3 {
		offset = 21
	}
	tag := header[offset:]
	if header[0] != 0xff || header[1] != 0xfb || header[2]>>2 != 0xd4>>2 ||
		(string(tag[:4]) != "Info" && string(tag[:4]) != "Xing") || binary.BigEndian.Uint32(tag[4:8]) != 15 {
		return 0, errors.New("未生成带精确时长的 48 kHz、256 kbps MP3")
	}
	frames := int64(binary.BigEndian.Uint32(tag[8:12]))
	delay := int64(tag[141])<<4 | int64(tag[142]>>4)
	padding := int64(tag[142]&15)<<8 | int64(tag[143])
	samples := frames*1152 - delay - padding
	if samples <= 0 || (frames+1)*768 != stat.Size() {
		return 0, errors.New("MP3 分片不完整")
	}
	return samples, nil
}

func EncodeRecording(ctx context.Context, dest string, pcm io.Reader, rate int) error {
	return encodeMP3(ctx, dest, pcm, 0, "-f", "s16le", "-ac", "1", "-ar", strconv.Itoa(rate), "-i", "pipe:0")
}

func EncodeTrack(ctx context.Context, dest string, wav io.Reader) error {
	return encodeMP3(ctx, dest, wav, 0, "-f", "wav", "-i", "pipe:0")
}

// The concat demuxer passes gapless skip-sample metadata for each file to
// the decoder. A single encoder writes the finished take, including its tail.
func JoinMP3(ctx context.Context, dest string, paths []string, expected int64) error {
	if len(paths) == 0 {
		return errors.New("没有可合并的录音")
	}
	var list strings.Builder
	mixed := false
	list.WriteString("ffconcat version 1.0\n")
	for _, path := range paths {
		if !strings.EqualFold(filepath.Ext(path), filepath.Ext(paths[0])) {
			mixed = true
		}
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
			return errors.New("录音路径无效")
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("录音分片不可用: %s", filepath.Base(path))
		}
		fmt.Fprintf(&list, "file '%s'\n", strings.ReplaceAll("file:"+filepath.ToSlash(path), "'", "'\\''"))
	}
	if mixed {
		// Sessions resumed after an upgrade may start with WAV and finish
		// with MP3. The concat demuxer cannot switch codecs mid-stream.
		return joinMixed(ctx, dest, paths)
	}
	return encodeMP3(ctx, dest, strings.NewReader(list.String()), expected, "-protocol_whitelist", "file,pipe", "-f", "concat", "-safe", "0", "-i", "pipe:0", "-ac", "1")
}

func joinMixed(ctx context.Context, dest string, paths []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		var err error
		for _, path := range paths {
			err = decodeMono(ctx, path, nil, CaptureRate, func(pcm io.Reader) error { _, err := io.Copy(w, pcm); return err })
			if err != nil {
				break
			}
		}
		w.CloseWithError(err)
		done <- err
	}()
	err := EncodeRecording(ctx, dest, r, CaptureRate)
	r.Close()
	cancel()
	return errors.Join(err, <-done)
}
