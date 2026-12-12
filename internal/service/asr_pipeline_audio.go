package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ci-trainer/internal/asr"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

const (
	reviewSampleRate   = media.PCMRate
	reviewSamplesPerMs = reviewSampleRate / 1000
	reviewPCMMaxSize   = media.MaxWAVPCMSize
	reviewMaxSamples   = reviewPCMMaxSize / media.PCMFrameBytes
	reviewWAVHeaderLen = 44
)

type reviewWave struct {
	ctx        context.Context
	file       *os.File
	compressed bool
	dataOffset int64
	samples    int64
}

type reviewClip struct {
	span asr.Request
	pcm  *io.SectionReader
}

func (wave *reviewWave) clip(start, end int64) (reviewClip, error) {
	if wave.compressed || start < 0 || end <= start || end > wave.samples {
		return reviewClip{}, errors.New("融合音频中的转写时间范围无效")
	}
	return reviewClip{
		span: asr.Request{Path: wave.file.Name(), StartSample: start, Samples: end - start},
		pcm:  io.NewSectionReader(wave.file, wave.dataOffset+start*media.PCMFrameBytes, (end-start)*media.PCMFrameBytes),
	}, nil
}

func (w *Workspace) mergedReviewPath(id string) string {
	return filepath.Join(w.sessionDir(id), mergedReviewName)
}

func validateReviewTimeline(session model.Session, segments []model.Segment) error {
	if !validID(session.ID) || len(segments) == 0 {
		return errors.New("此练习没有有效的复盘片段")
	}
	var previousSequence int
	var previousEnd int64
	for _, segment := range segments {
		if segment.SessionID != session.ID || segment.SeqIndex <= previousSequence {
			return errors.New("复盘片段序号无效或重复")
		}
		if segment.SourceStartMs < 0 || segment.SourceEndMs <= segment.SourceStartMs || segment.SourceEndMs > session.DurationMs {
			return fmt.Errorf("片段 %d 的原文时间范围无效", segment.SeqIndex)
		}
		if segment.SourceStartMs < previousEnd {
			return fmt.Errorf("片段 %d 与前一段的原文时间范围重叠", segment.SeqIndex)
		}
		if session.PracticeMode == model.Simultaneous {
			tail := segment.TargetDurationMs - (segment.SourceEndMs - segment.SourceStartMs)
			if (previousSequence > 0 && segment.SourceStartMs != previousEnd) ||
				tail < 0 || (tail > 0 && (segment.SourceEndMs != session.DurationMs || tail > maxInterpretationTailMs)) {
				return fmt.Errorf("同传片段 %d 与原文时间轴不一致", segment.SeqIndex)
			}
		}
		previousSequence, previousEnd = segment.SeqIndex, segment.SourceEndMs
	}
	return nil
}

func (w *Workspace) cachedReviewAudio(session model.Session, segments []model.Segment) (*reviewWave, error) {
	if err := validateReviewTimeline(session, segments); err != nil {
		return nil, err
	}
	path := w.resolvedMergedPath(session)
	if path == "" {
		return nil, errors.New("此练习尚未生成原译融合音频")
	}
	wave, err := openReviewCache(path, segments[len(segments)-1].MergedTargetEndSample)
	if err != nil {
		return nil, err
	}
	wave.ctx = w.ctx
	var start int64
	for _, segment := range segments {
		if session.PracticeMode == model.Simultaneous &&
			(segment.MergedSourceEndSample-start != (segment.SourceEndMs-segment.SourceStartMs)*reviewSamplesPerMs ||
				segment.MergedTargetEndSample-segment.MergedSourceEndSample != segment.TargetDurationMs*reviewSamplesPerMs) {
			wave.file.Close()
			return nil, errors.New("同传录音与原文的采样位置不一致")
		}
		// Older exports may contain shortened source cuts. Their measured sample
		// boundaries are still safe to use without needing the original media.
		if segment.MergedSourceEndSample <= start || segment.MergedTargetEndSample <= segment.MergedSourceEndSample ||
			segment.MergedTargetEndSample > wave.samples ||
			segment.MergedSourceStartMs != reviewMilliseconds(start) ||
			segment.MergedSourceEndMs != reviewMilliseconds(segment.MergedSourceEndSample) ||
			segment.MergedTargetStartMs != segment.MergedSourceEndMs ||
			segment.MergedTargetEndMs != reviewMilliseconds(segment.MergedTargetEndSample) {
			wave.file.Close()
			return nil, errors.New("融合音频边界无效，请重新生成")
		}
		start = segment.MergedTargetEndSample
	}
	if start != wave.samples {
		wave.file.Close()
		return nil, errors.New("融合音频与片段时长不一致，请重新生成")
	}
	return wave, nil
}

func (s *ReviewService) mergeAudio(ctx context.Context, session model.Session, segments []model.Segment, mergedPair func(int)) (*reviewWave, error) {
	if cached, err := s.w.cachedReviewAudio(session, segments); err == nil {
		return cached, nil
	}
	if err := validateReviewTimeline(session, segments); err != nil {
		return nil, err
	}
	// Check the sum before starting FFmpeg and multiply only within the WAV limit.
	remaining := int64(reviewMaxSamples)
	for _, segment := range segments {
		duration := segment.SourceEndMs - segment.SourceStartMs
		if duration > remaining/reviewSamplesPerMs {
			return nil, errors.New("练习音频超过单个 WAV 可支持的 4 GiB 大小")
		}
		remaining -= duration * reviewSamplesPerMs
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	sessionDir := s.w.sessionDir(session.ID)
	if err := os.MkdirAll(sessionDir, 0700); err != nil {
		return nil, err
	}
	staged, err := os.CreateTemp(sessionDir, ".merge-*.wav")
	if err != nil {
		return nil, err
	}
	defer os.Remove(staged.Name())
	defer staged.Close()
	if _, err := staged.Write(make([]byte, reviewWAVHeaderLen)); err != nil {
		return nil, err
	}
	sourceSamples := reviewMaxSamples - remaining
	cursor, err := s.stageReviewAudio(ctx, session, segments, staged, sourceSamples/reviewSamplesPerMs, mergedPair)
	if err != nil {
		return nil, err
	}
	header := media.WAVHeader(uint32(cursor * media.PCMFrameBytes))
	if _, err := staged.WriteAt(header[:], 0); err != nil {
		return nil, err
	}
	if err := errors.Join(staged.Sync(), staged.Close()); err != nil {
		return nil, err
	}
	checked, err := openReviewWave(staged.Name())
	if err != nil {
		return nil, fmt.Errorf("校验原译融合音频: %w", err)
	}
	checked.file.Close()
	if checked.samples != cursor {
		return nil, errors.New("拼接后的音频长度未匹配各片段边界")
	}
	session.MergedAudioPath = sessionStoredPath(session.ID, mergedReviewName)
	publishPath := staged.Name()
	// Keep exact, offline replay for legacy PCM sessions. Newly recorded
	// sessions only retain MP3; the staging data is removed on every return.
	if slices.ContainsFunc(segments, func(segment model.Segment) bool {
		return strings.EqualFold(segment.TargetAudioPath, recordingStoredPath(segment.SessionID, segment.SeqIndex))
	}) {
		session.MergedAudioPath = sessionStoredPath(session.ID, mergedMP3Name)
		publishPath = staged.Name() + ".mp3"
		defer os.Remove(publishPath)
		input, err := os.Open(staged.Name())
		if err != nil {
			return nil, err
		}
		if err := errors.Join(media.EncodeTrack(ctx, publishPath, input), input.Close()); err != nil {
			return nil, err
		}
	}
	if err := s.persistMerge(ctx, session, segments, publishPath); err != nil {
		return nil, err
	}
	return s.w.cachedReviewAudio(session, segments)
}

func (s *ReviewService) persistMerge(ctx context.Context, session model.Session, segments []model.Segment, staged string) error {
	if session.PracticeMode == model.Simultaneous {
		for _, segment := range segments {
			if segment.MergedTargetEndSample-segment.MergedSourceEndSample != segment.TargetDurationMs*reviewSamplesPerMs {
				return fmt.Errorf("同传片段 %d 的录音长度与保存时不一致", segment.SeqIndex)
			}
		}
	}
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET merged_audio_path=?,review_model_id='',review_model_name='' WHERE id=? AND status='completed'`,
		session.MergedAudioPath, session.ID)
	if err := changed(result, err, "已完成的练习"); err != nil {
		return err
	}
	for _, segment := range segments {
		result, err := tx.ExecContext(ctx, `UPDATE segments SET merged_source_start_ms=?,merged_source_end_ms=?,
			merged_target_start_ms=?,merged_target_end_ms=?,merged_source_end_sample=?,merged_target_end_sample=? WHERE id=? AND session_id=?`,
			segment.MergedSourceStartMs, segment.MergedSourceEndMs, segment.MergedTargetStartMs, segment.MergedTargetEndMs,
			segment.MergedSourceEndSample, segment.MergedTargetEndSample, segment.ID, session.ID)
		if err := changed(result, err, "用于复盘的片段"); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(staged, s.w.resolvedMergedPath(session)); err != nil {
		return fmt.Errorf("保存原译融合音频: %w", err)
	}
	// The cache is reused only when its path and every boundary were committed.
	return tx.Commit()
}

func reviewMilliseconds(sample int64) int64 {
	// Milliseconds are only a display projection; ASR cuts use exact samples.
	return (sample + reviewSamplesPerMs/2) / reviewSamplesPerMs
}

func openReviewWave(path string) (*reviewWave, error) {
	file, layout, err := media.OpenWAV(path)
	if err != nil {
		return nil, err
	}
	return &reviewWave{file: file, dataOffset: layout.DataOffset, samples: layout.Samples}, nil
}
