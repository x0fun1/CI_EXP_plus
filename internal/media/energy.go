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

type energyChunk struct {
	start int
	pcm   []byte
}

type energyResult struct {
	start int
	db    []int8
}

func EnergyEnvelope(ctx context.Context, input string) ([]int8, error) {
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
				results <- energyResult{start: chunk.start, db: rmsFrames(chunk.pcm)}
			}
		}()
	}
	envelope := make([]int8, 0, 4096)
	var collector sync.WaitGroup
	collector.Add(1)
	go func() {
		defer collector.Done()
		for result := range results {
			end := result.start + len(result.db)
			if end > len(envelope) {
				envelope = append(envelope, make([]int8, end-len(envelope))...)
			}
			copy(envelope[result.start:end], result.db)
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

func rmsFrames(pcm []byte) []int8 {
	frames := (len(pcm) + energyFrameBytes - 1) / energyFrameBytes
	out := make([]int8, frames)
	for frame := range frames {
		start := frame * energyFrameBytes
		end := min(len(pcm), start+energyFrameBytes)
		var sum uint64
		samples := 0
		for offset := start; offset+1 < end; offset += 2 {
			sample := int64(int16(binary.LittleEndian.Uint16(pcm[offset : offset+2])))
			sum += uint64(sample * sample)
			samples++
		}
		if samples == 0 || sum == 0 {
			out[frame] = -127
			continue
		}
		rms := math.Sqrt(float64(sum) / float64(samples))
		decibels := int(math.Round(20 * math.Log10(rms/32768)))
		out[frame] = int8(max(-127, min(0, decibels)))
	}
	return out
}

func SilenceCuePoints(energy []int8, durationMs int64) []int64 {
	const frameMs = int64(20)
	const minimumVoiceFrames = 6
	const minimumPauseFrames = 100
	const minimumCueMs = int64(3000)

	if len(energy) < minimumVoiceFrames*2 || durationMs <= 0 {
		return []int64{}
	}
	var histogram [128]int
	for _, level := range energy {
		histogram[int(max(-127, min(0, level)))+127]++
	}
	percentile := max(0, len(energy)/20)
	noiseFloor := -127
	for index, count := range histogram {
		percentile -= count
		if percentile < 0 {
			noiseFloor = index - 127
			break
		}
	}
	threshold := max(-60, min(-48, noiseFloor+10))

	active := make([]bool, len(energy))
	for index, level := range energy {
		active[index] = int(level) >= threshold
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
		if start > 0 && index < len(active) && index-start <= 6 {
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
			pauseFrames := start - previousEnd
			cueMs := int64(previousEnd) * frameMs
			if pauseFrames >= minimumPauseFrames && cueMs >= minimumCueMs && cueMs < durationMs &&
				(len(cues) == 0 || cueMs-cues[len(cues)-1] >= minimumCueMs) {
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

func EnergyPeaks(energy []int8, durationMs int64, buckets int) ([]float32, error) {
	if len(energy) == 0 || durationMs <= 0 || buckets <= 0 {
		return nil, errors.New("波形参数无效")
	}
	peaks := make([]float32, buckets*2)
	for index, level := range energy {
		start := min(buckets-1, int(float64(index)*20*float64(buckets)/float64(durationMs)))
		end := min(buckets, int(math.Ceil(float64(index+1)*20*float64(buckets)/float64(durationMs))))
		if end <= start {
			end = start + 1
		}
		amplitude := float32(0)
		if level > -127 {
			amplitude = float32(math.Pow(10, float64(level)/20))
		}
		for bucket := start; bucket < end; bucket++ {
			peaks[bucket*2] = max(peaks[bucket*2], amplitude)
			peaks[bucket*2+1] = min(peaks[bucket*2+1], -amplitude)
		}
	}
	return peaks, nil
}
