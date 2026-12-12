package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"ci-trainer/internal/media"
)

func openReviewCache(path string, samples int64) (*reviewWave, error) {
	if filepath.Ext(path) != ".mp3" {
		return openReviewWave(path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	count, err := media.EncodedSamples(file)
	if err != nil || samples <= 0 || samples > reviewMaxSamples || count != samples*(media.CaptureRate/media.PCMRate) {
		file.Close()
		return nil, errors.New("复盘 MP3 不完整或与片段边界不符")
	}
	return &reviewWave{file: file, samples: samples, compressed: true}, nil
}

// The native ASR child requires a seekable 16 kHz input. Its scratch file is
// scoped to the job and is never published as a recording or a review cache.
func (wave *reviewWave) decodeForASR(ctx context.Context) (*reviewWave, error) {
	f, err := os.CreateTemp(filepath.Dir(wave.file.Name()), ".recognize-*")
	if err != nil {
		return nil, err
	}
	size := wave.samples * media.PCMFrameBytes
	header := media.WAVHeader(uint32(size))
	if _, err = f.Write(header[:]); err == nil {
		err = media.DecodePCM(ctx, wave.file.Name(), nil, func(pcm io.Reader) error {
			n, err := io.Copy(f, io.LimitReader(pcm, size+1))
			if err == nil && n != size {
				return errors.New("解码后的复盘时长与片段边界不一致")
			}
			return err
		})
	}
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return &reviewWave{file: f, samples: wave.samples, dataOffset: reviewWAVHeaderLen}, nil
}

// The HTTP player can seek at arbitrary byte offsets. Decode just the windows
// currently serving both channels; never expand an entire session on seek.
type mp3ReviewReader struct {
	ctx     context.Context
	path    string
	samples int64
	blocks  [2]struct {
		start int64
		data  []byte
	}
	next int
}

func (r *mp3ReviewReader) ReadAt(dst []byte, off int64) (int, error) {
	const blockMS = 60000
	const perMS = reviewSamplesPerMs * media.PCMFrameBytes
	const blockBytes = blockMS * perMS
	n := 0
	for n < len(dst) {
		if off < 0 || off >= r.samples*media.PCMFrameBytes {
			return n, io.EOF
		}
		start := off / blockBytes * blockBytes
		var data []byte
		for _, block := range r.blocks {
			if block.start == start && block.data != nil {
				data = block.data
				break
			}
		}
		if data == nil {
			end := min(start+blockBytes, r.samples*media.PCMFrameBytes)
			data = make([]byte, end-start)
			// A short preroll fills the MP3 bit reservoir before a range boundary.
			window := media.AudioWindow{StartMs: max(0, start/perMS-1000), EndMs: (end + perMS - 1) / perMS}
			err := media.DecodePCM(r.ctx, r.path, &window, func(pcm io.Reader) error {
				if _, err := io.CopyN(io.Discard, pcm, start-window.StartMs*perMS); err != nil {
					return err
				}
				_, err := io.ReadFull(pcm, data)
				return err
			})
			if err != nil {
				return n, err
			}
			r.blocks[r.next].start, r.blocks[r.next].data = start, data
			r.next = 1 - r.next
		}
		copied := copy(dst[n:], data[off-start:])
		n += copied
		off += int64(copied)
	}
	return n, nil
}
