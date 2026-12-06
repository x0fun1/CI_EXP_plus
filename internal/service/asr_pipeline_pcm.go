package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"ci-trainer/internal/fileio"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

var reviewPCMScratch = sync.Pool{New: func() any { return new([64 << 10]byte) }}

func (s *ReviewService) stageReviewAudio(ctx context.Context, session model.Session, segments []model.Segment, out *os.File, selectedMs int64, mergedPair func(int)) (int64, error) {
	// Keep the source stable until all its samples are in the staged data file.
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	sourceFile, err := s.w.checkedSessionSource(session)
	if err != nil {
		return 0, fmt.Errorf("无法读取原声文件并生成融合音频: %w", err)
	}
	scratch := reviewPCMScratch.Get().(*[64 << 10]byte)
	buf := scratch[:]
	defer func() {
		clear(buf)
		reviewPCMScratch.Put(scratch)
	}()
	if wave, err := openReviewWave(sourceFile); err == nil {
		defer wave.file.Close()
		return s.appendReviewPairs(ctx, segments, out, buf, func(start, end int64) error {
			count := (end - start) * reviewSamplesPerMs
			var available int64
			if start <= wave.samples/reviewSamplesPerMs {
				first := start * reviewSamplesPerMs
				available = min(count, wave.samples-first)
				reader := io.NewSectionReader(wave.file, wave.dataOffset+first*media.PCMFrameBytes, available*media.PCMFrameBytes)
				if err := copyReviewBytes(ctx, out, reader, available*media.PCMFrameBytes, buf); err != nil {
					return err
				}
			}
			return writeReviewSilence(ctx, out, (count-available)*media.PCMFrameBytes, buf)
		}, mergedPair)
	}
	first, last := segments[0].SourceStartMs, segments[len(segments)-1].SourceEndMs
	reported := 0
	report := func(count int) {
		if count > reported {
			reported = count
			mergedPair(count)
		}
	}
	// Wide gaps can make one sequential decode substantially more expensive
	// than seeking. Keep that sparse case on independent bounded windows.
	if last-first <= max(300_000, 8*selectedMs) {
		position := first
		var cursor int64
		var composeErr error
		err := media.DecodePCM(ctx, sourceFile, &media.AudioWindow{StartMs: first, EndMs: last}, func(pcm io.Reader) error {
			cursor, composeErr = s.appendReviewPairs(ctx, segments, out, buf, func(start, end int64) error {
				if err := copyReviewBytes(ctx, io.Discard, pcm, (start-position)*reviewSamplesPerMs*media.PCMFrameBytes, buf); err != nil {
					return err
				}
				position = end
				return copyReviewBytes(ctx, out, pcm, (end-start)*reviewSamplesPerMs*media.PCMFrameBytes, buf)
			}, report)
			return composeErr
		})
		if err == nil {
			return cursor, nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		var sourceErr *reviewSourceError
		if composeErr != nil && (!errors.As(composeErr, &sourceErr) || !errors.Is(sourceErr.cause, io.ErrUnexpectedEOF)) {
			return 0, err
		}
		// Some formats have discontinuous timestamps or a damaged unselected
		// region. Reset staging and fall back to individually sought spans.
		if resetErr := out.Truncate(reviewWAVHeaderLen); resetErr != nil {
			return 0, errors.Join(err, resetErr)
		}
		if _, resetErr := out.Seek(reviewWAVHeaderLen, io.SeekStart); resetErr != nil {
			return 0, errors.Join(err, resetErr)
		}
	}
	return s.appendReviewPairs(ctx, segments, out, buf, func(start, end int64) error {
		return media.DecodePCM(ctx, sourceFile, &media.AudioWindow{StartMs: start, EndMs: end}, func(pcm io.Reader) error {
			return copyReviewBytes(ctx, out, pcm, (end-start)*reviewSamplesPerMs*media.PCMFrameBytes, buf)
		})
	}, report)
}

type reviewSourceError struct {
	sequence int
	cause    error
}

func (err *reviewSourceError) Error() string {
	return fmt.Sprintf("提取片段 %d 原文音频: %v", err.sequence, err.cause)
}
func (err *reviewSourceError) Unwrap() error { return err.cause }

func (s *ReviewService) appendReviewPairs(ctx context.Context, segments []model.Segment, out io.Writer, buf []byte,
	writeSource func(int64, int64) error, mergedPair func(int)) (int64, error) {
	var cursor int64
	for i := range segments {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		segment := &segments[i]
		targetFile := s.w.recordingPath(*segment)
		if targetFile == "" {
			return 0, fmt.Errorf("片段 %d 的译文路径无效", segment.SeqIndex)
		}
		if info, err := os.Stat(targetFile); err != nil || !info.Mode().IsRegular() {
			return 0, fmt.Errorf("找不到片段 %d 的译文录音", segment.SeqIndex)
		}
		sourceSamples := (segment.SourceEndMs - segment.SourceStartMs) * reviewSamplesPerMs
		if sourceSamples >= reviewMaxSamples-cursor {
			return 0, errors.New("练习音频超过单个 WAV 可支持的 4 GiB 大小")
		}
		if err := writeSource(segment.SourceStartMs, segment.SourceEndMs); err != nil {
			return 0, &reviewSourceError{sequence: segment.SeqIndex, cause: err}
		}
		targetSamples, err := appendTargetPCM(ctx, out, targetFile, reviewMaxSamples-cursor-sourceSamples, buf)
		if err != nil {
			return 0, fmt.Errorf("读取片段 %d 译文音频: %w", segment.SeqIndex, err)
		}
		segment.MergedSourceStartMs = reviewMilliseconds(cursor)
		segment.MergedSourceEndSample = cursor + sourceSamples
		segment.MergedSourceEndMs = reviewMilliseconds(segment.MergedSourceEndSample)
		segment.MergedTargetStartMs = segment.MergedSourceEndMs
		cursor = segment.MergedSourceEndSample + targetSamples
		segment.MergedTargetEndSample = cursor
		segment.MergedTargetEndMs = reviewMilliseconds(cursor)
		mergedPair(i + 1)
	}
	return cursor, nil
}

func appendTargetPCM(ctx context.Context, out io.Writer, path string, limit int64, buf []byte) (int64, error) {
	if wave, err := openReviewWave(path); err == nil {
		defer wave.file.Close()
		if wave.samples > limit {
			return 0, errors.New("练习音频超过单个 WAV 可支持的 4 GiB 大小")
		}
		length := wave.samples * media.PCMFrameBytes
		return wave.samples, copyReviewBytes(ctx, out, io.NewSectionReader(wave.file, wave.dataOffset, length), length, buf)
	}
	// Older practice files need not already be normalized PCM WAV.
	var length int64
	err := media.DecodePCM(ctx, path, nil, func(pcm io.Reader) error {
		n, err := io.CopyBuffer(struct{ io.Writer }{out}, fileio.Reader{Context: ctx, Source: io.LimitReader(pcm, limit*media.PCMFrameBytes+1)}, buf)
		length = n
		if err == nil && n > limit*media.PCMFrameBytes {
			return errors.New("练习音频超过单个 WAV 可支持的 4 GiB 大小")
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	if length == 0 || length%media.PCMFrameBytes != 0 {
		return 0, errors.New("录音没有完整的 PCM 音频样本")
	}
	return length / media.PCMFrameBytes, nil
}

func copyReviewBytes(ctx context.Context, out io.Writer, input io.Reader, length int64, buf []byte) error {
	if length == 0 {
		return nil
	}
	n, err := io.CopyBuffer(struct{ io.Writer }{out}, fileio.Reader{Context: ctx, Source: io.LimitReader(input, length)}, buf)
	if err == nil && n != length {
		return io.ErrUnexpectedEOF
	}
	return err
}

func writeReviewSilence(ctx context.Context, out io.Writer, length int64, buf []byte) error {
	if length > 0 {
		clear(buf)
	}
	for length > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := out.Write(buf[:min(int64(len(buf)), length)])
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		length -= int64(n)
	}
	return nil
}
