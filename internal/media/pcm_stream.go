package media

import (
	"context"
	"errors"
	"io"
	"math"
	"strconv"
	"time"
)

type AudioWindow struct{ StartMs, EndMs int64 }

// DecodePCM streams a normalized audio track. A window preserves the original
// playback timeline, padding silence if the selected audio ends before video.
func DecodePCM(ctx context.Context, path string, window *AudioWindow, consume func(io.Reader) error) error {
	return decodeMono(ctx, path, window, PCMRate, consume)
}

func decodeMono(ctx context.Context, path string, window *AudioWindow, rate int, consume func(io.Reader) error) error {
	samplesPerMs := int64(rate / 1000)
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if window != nil {
		duration := window.EndMs - window.StartMs
		if window.StartMs < 0 || window.EndMs <= window.StartMs || duration > math.MaxInt64/(samplesPerMs*PCMFrameBytes) {
			return errors.New("提取原声音频的时间范围无效")
		}
		args = append(args, "-ss", seconds(window.StartMs), "-i", path, "-t", seconds(duration))
		samples := strconv.FormatInt(duration*samplesPerMs, 10)
		filter := "aresample=" + strconv.Itoa(rate) + ":async=1:first_pts=0,apad=whole_len=" + samples + ",atrim=end_sample=" + samples
		args = append(args, "-af", filter)
	} else {
		args = append(args, "-i", path)
	}
	binary, err := Tool("ffmpeg")
	if err != nil {
		return err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := Command(child, binary, append(args, "-map", "0:a:0", "-ac", "1", "-ar", strconv.Itoa(rate), "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")...)
	var stderr logTail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	readErr := consume(pipe)
	if readErr == nil {
		// Let the child close stdout even when the consumer read a known size.
		_, readErr = io.Copy(io.Discard, pipe)
	} else if !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		cancel()
		_ = cmd.Wait()
		return readErr
	}
	if err := cmd.Wait(); err != nil {
		return processError(ctx, "ffmpeg", err, string(stderr))
	}
	return readErr
}

type logTail []byte

func (t *logTail) Write(p []byte) (int, error) {
	const limit = 1200
	n := len(p)
	if n >= limit {
		*t = append((*t)[:0], p[n-limit:]...)
		return n, nil
	}
	if drop := len(*t) + n - limit; drop > 0 {
		copy(*t, (*t)[drop:])
		*t = (*t)[:len(*t)-drop]
	}
	*t = append(*t, p...)
	return n, nil
}
