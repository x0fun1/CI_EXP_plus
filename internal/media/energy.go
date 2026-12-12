package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"sync"
)

const energyFrameSamples = 160
const energyFrameBytes = energyFrameSamples * 2
const energyFramesPerChunk = 512

type EnergyFrame struct {
	RMSDB  int8
	PeakDB int8
}

type energyChunk struct {
	start int
	pcm   []byte
}

type energyResult struct {
	start  int
	frames []EnergyFrame
}

func EnergyEnvelope(ctx context.Context, input string) ([]EnergyFrame, error) {
	binaryPath, err := Tool("ffmpeg")
	if err != nil {
		return nil, err
	}
	processCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr bytes.Buffer
	cmd := Command(processCtx, binaryPath, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", input,
		"-vn", "-sn", "-dn", "-map", "0:a:0", "-ac", "1", "-ar", "8000", "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	workers := min(4, max(1, runtime.GOMAXPROCS(0)))
	jobs := make(chan energyChunk, workers*2)
	results := make(chan energyResult, workers*2)
	var workerGroup sync.WaitGroup
	workerGroup.Add(workers)
	for range workers {
		go func() {
			defer workerGroup.Done()
			for chunk := range jobs {
				if processCtx.Err() != nil {
					continue
				}
				results <- energyResult{start: chunk.start, frames: energyFrames(chunk.pcm)}
			}
		}()
	}
	envelope := make([]EnergyFrame, 0, 4096)
	var collector sync.WaitGroup
	collector.Add(1)
	go func() {
		defer collector.Done()
		for result := range results {
			end := result.start + len(result.frames)
			if end > len(envelope) {
				envelope = append(envelope, make([]EnergyFrame, end-len(envelope))...)
			}
			copy(envelope[result.start:end], result.frames)
		}
	}()

	reader := make([]byte, energyFrameBytes*energyFramesPerChunk)
	var nextFrame int
	var readErr error
	for {
		count, err := io.ReadFull(pipe, reader)
		count -= count % 2
		if count > 0 {
			pcm := append([]byte(nil), reader[:count]...)
			select {
			case jobs <- energyChunk{start: nextFrame, pcm: pcm}:
				nextFrame += (count + energyFrameBytes - 1) / energyFrameBytes
			case <-processCtx.Done():
				readErr = processCtx.Err()
				break
			}
		}
		if readErr != nil {
			break
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				readErr = err
				cancel()
			}
			break
		}
	}
	close(jobs)
	workerGroup.Wait()
	close(results)
	collector.Wait()
	if err := cmd.Wait(); err != nil {
		return nil, processError(processCtx, "ffmpeg", err, stderr.String())
	}
	if readErr != nil {
		return nil, fmt.Errorf("读取 FFmpeg 音频流: %w", readErr)
	}
	if len(envelope) == 0 {
		return nil, errors.New("音轨没有可读取的样本")
	}
	return envelope, nil
}

func energyFrames(pcm []byte) []EnergyFrame {
	frames := (len(pcm) + energyFrameBytes - 1) / energyFrameBytes
	out := make([]EnergyFrame, frames)
	for frame := range frames {
		start := frame * energyFrameBytes
		end := min(len(pcm), start+energyFrameBytes)
		var sum uint64
		var peak int64
		samples := 0
		for offset := start; offset+1 < end; offset += 2 {
			sample := int64(int16(binary.LittleEndian.Uint16(pcm[offset : offset+2])))
			magnitude := sample
			if magnitude < 0 {
				magnitude = -magnitude
			}
			sum += uint64(magnitude * magnitude)
			peak = max(peak, magnitude)
			samples++
		}
		if samples == 0 {
			out[frame] = EnergyFrame{RMSDB: -127, PeakDB: -127}
			continue
		}
		rms := math.Sqrt(float64(sum) / float64(samples))
		out[frame] = EnergyFrame{RMSDB: dbFS(rms), PeakDB: dbFS(float64(peak))}
	}
	return out
}

func dbFS(amplitude float64) int8 {
	if amplitude <= 0 {
		return -127
	}
	decibels := int(math.Round(20 * math.Log10(amplitude/32768)))
	return int8(max(-127, min(0, decibels)))
}

func SilenceCuePoints(energy []EnergyFrame, durationMs int64) []int64 {
	const frameMs = int64(20)
	const minimumVoiceFrames = 6
	const shortGapFrames = 6
	const minimumPauseMs = int64(2500)
	const silenceGuardMs = int64(700)
	const silenceRMSDB = int8(-68)
	const silencePeakDB = int8(-54)

	if len(energy) < minimumVoiceFrames*2 || durationMs <= 0 {
		return []int64{}
	}

	active := make([]bool, len(energy))
	for index, frame := range energy {
		active[index] = frame.RMSDB > silenceRMSDB || frame.PeakDB > silencePeakDB
	}
	for index := 0; index < len(active); {
		if active[index] {
			index++
			continue
		}
		start := index
		for index < len(active) && !active[index] {
			index++
		}
		if start > 0 && index < len(active) && index-start <= shortGapFrames {
			for fill := start; fill < index; fill++ {
				active[fill] = true
			}
		}
	}
	for index := 0; index < len(active); {
		if !active[index] {
			index++
			continue
		}
		start := index
		for index < len(active) && active[index] {
			index++
		}
		if index-start < minimumVoiceFrames {
			for clearIndex := start; clearIndex < index; clearIndex++ {
				active[clearIndex] = false
			}
		}
	}

	var cues []int64
	var previousEnd int = -1
	for index := 0; index < len(active); {
		if !active[index] {
			index++
			continue
		}
		start := index
		for index < len(active) && active[index] {
			index++
		}
		if previousEnd >= 0 {
			pauseMs := int64(start-previousEnd) * frameMs
			cueMs := int64(previousEnd)*frameMs + silenceGuardMs
			if pauseMs > minimumPauseMs && cueMs > 0 && cueMs < durationMs &&
				(len(cues) == 0 || cueMs > cues[len(cues)-1]) {
				cues = append(cues, cueMs)
			}
		}
		previousEnd = index
	}
	if cues == nil {
		return []int64{}
	}
	return cues
}

func EnergyPeaks(energy []EnergyFrame, durationMs int64, buckets int) ([]float32, error) {
	if len(energy) == 0 || durationMs <= 0 || buckets <= 0 {
		return nil, errors.New("波形参数无效")
	}
	peaks := make([]float32, buckets*2)
	for index, frame := range energy {
		start := min(buckets-1, int(float64(index)*20*float64(buckets)/float64(durationMs)))
		end := min(buckets, int(math.Ceil(float64(index+1)*20*float64(buckets)/float64(durationMs))))
		if end <= start {
			end = start + 1
		}
		amplitude := float32(0)
		if frame.PeakDB > -127 {
			amplitude = float32(math.Pow(10, float64(frame.PeakDB)/20))
		}
		for bucket := start; bucket < end; bucket++ {
			peaks[bucket*2] = max(peaks[bucket*2], amplitude)
			peaks[bucket*2+1] = min(peaks[bucket*2+1], -amplitude)
		}
	}
	return peaks, nil
}
