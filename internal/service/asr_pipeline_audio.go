package service

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

const (
	reviewSampleRate = 16000
	reviewPCMMaxSize = (1 << 32) - 37 // Standard RIFF/WAV stores its size in a uint32.
)

type reviewWave struct {
	file       *os.File
	dataOffset int64
	samples    int64
}

func (w *Workspace) mergedReviewPath(id string) string {
	return filepath.Join(w.sessionDir(id), mergedReviewName)
}

func (w *Workspace) cachedReviewAudio(session model.Session, segments []model.Segment) (*reviewWave, error) {
	path := w.resolvedMergedPath(session)
	if path == "" {
		return nil, errors.New("此练习尚未生成原译融合音频")
	}
	wave, err := openReviewWave(path)
	if err != nil {
		return nil, err
	}
	var start int64
	for _, segment := range segments {
		if segment.MergedSourceEndSample <= start || segment.MergedTargetEndSample <= segment.MergedSourceEndSample ||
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
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	sessionDir := s.w.sessionDir(session.ID)
	if err := os.MkdirAll(sessionDir, 0700); err != nil {
		return nil, err
	}
	workDir, err := os.MkdirTemp(sessionDir, ".merge-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	manifest, cursor, err := s.stageReviewAudio(ctx, session, segments, workDir, mergedPair)
	if err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(workDir, "audio.ffconcat")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0600); err != nil {
		return nil, err
	}
	staged := filepath.Join(workDir, "merged.wav")
	if _, err := media.Run(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-f", "concat", "-safe", "1",
		"-protocol_whitelist", "file", "-i", manifestPath, "-map", "0:a:0", "-c:a", "copy", "-f", "wav", staged); err != nil {
		return nil, fmt.Errorf("拼接原译融合音频: %w", err)
	}
	if samples, err := countReviewSamples(staged); err != nil || samples != cursor {
		if err != nil {
			return nil, fmt.Errorf("校验原译融合音频: %w", err)
		}
		return nil, errors.New("拼接后的音频长度未匹配各片段边界")
	}
	session.MergedAudioPath = sessionStoredPath(session.ID, mergedReviewName)
	if err := s.persistMerge(ctx, session, segments, staged); err != nil {
		return nil, err
	}
	return s.w.cachedReviewAudio(session, segments)
}

func (s *ReviewService) stageReviewAudio(ctx context.Context, session model.Session, segments []model.Segment, workDir string, mergedPair func(int)) (string, int64, error) {
	// Only these source reads depend on the active library. The finished cuts
	// are in the data directory, so merging and transcription can keep running.
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	sourceFile, err := s.w.checkedSessionSource(session)
	if err != nil {
		return "", 0, fmt.Errorf("无法读取原声文件并生成融合音频: %w", err)
	}

	var manifest strings.Builder
	manifest.WriteString("ffconcat version 1.0\n")
	var cursor int64
	for i := range segments {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		segment := &segments[i]
		if segment.SourceStartMs < 0 || segment.SourceEndMs <= segment.SourceStartMs {
			return "", 0, fmt.Errorf("片段 %d 的原文时间范围无效", segment.SeqIndex)
		}
		targetFile := s.w.recordingPath(*segment)
		if targetFile == "" {
			return "", 0, fmt.Errorf("片段 %d 的译文路径无效", segment.SeqIndex)
		}
		if info, err := os.Stat(targetFile); err != nil || !info.Mode().IsRegular() {
			return "", 0, fmt.Errorf("找不到片段 %d 的译文录音", segment.SeqIndex)
		}
		sourceName := fmt.Sprintf("part-%06d-source.wav", i)
		targetName := fmt.Sprintf("part-%06d-target.wav", i)
		sourcePath := filepath.Join(workDir, sourceName)
		targetPath := filepath.Join(workDir, targetName)
		if err := media.ExtractWAV(ctx, sourceFile, sourcePath, segment.SourceStartMs, segment.SourceEndMs); err != nil {
			return "", 0, fmt.Errorf("提取片段 %d 原文音频: %w", segment.SeqIndex, err)
		}
		if _, err := media.Run(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", targetFile,
			"-map", "0:a:0", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-f", "wav", targetPath); err != nil {
			return "", 0, fmt.Errorf("转换片段 %d 译文音频: %w", segment.SeqIndex, err)
		}
		sourceSamples, err := countReviewSamples(sourcePath)
		if err != nil {
			return "", 0, fmt.Errorf("读取片段 %d 原文音频: %w", segment.SeqIndex, err)
		}
		targetSamples, err := countReviewSamples(targetPath)
		if err != nil {
			return "", 0, fmt.Errorf("读取片段 %d 译文音频: %w", segment.SeqIndex, err)
		}
		segment.MergedSourceStartMs = reviewMilliseconds(cursor)
		segment.MergedSourceEndSample = cursor + sourceSamples
		segment.MergedSourceEndMs = reviewMilliseconds(segment.MergedSourceEndSample)
		segment.MergedTargetStartMs = segment.MergedSourceEndMs
		cursor = segment.MergedSourceEndSample + targetSamples
		segment.MergedTargetEndSample = cursor
		segment.MergedTargetEndMs = reviewMilliseconds(cursor)
		if cursor*2 > reviewPCMMaxSize {
			return "", 0, errors.New("练习音频超过单个 WAV 可支持的 4 GiB 大小")
		}
		fmt.Fprintf(&manifest, "file '%s'\nfile '%s'\n", sourceName, targetName)
		mergedPair(i + 1)
	}
	return manifest.String(), cursor, nil
}

func (s *ReviewService) persistMerge(ctx context.Context, session model.Session, segments []model.Segment, staged string) error {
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
	if err := os.Rename(staged, s.w.mergedReviewPath(session.ID)); err != nil {
		return fmt.Errorf("保存原译融合音频: %w", err)
	}
	// The cache is reused only when its path and every boundary were committed.
	return tx.Commit()
}

func reviewMilliseconds(sample int64) int64 {
	return (sample + reviewSampleRate/2000) / (reviewSampleRate / 1000)
}

func countReviewSamples(path string) (int64, error) {
	wave, err := openReviewWave(path)
	if err != nil {
		return 0, err
	}
	return wave.samples, wave.file.Close()
}

// Only headers are read here. A consolidated review can be hundreds of MB.
func openReviewWave(path string) (*reviewWave, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("本地融合音频不是普通文件")
	}
	wave, err := readReviewWave(file, info.Size())
	if err != nil {
		file.Close()
	}
	return wave, err
}

func readReviewWave(file *os.File, size int64) (*reviewWave, error) {
	header := make([]byte, 12)
	if _, err := file.ReadAt(header, 0); err != nil {
		return nil, fmt.Errorf("读取 WAV 文件头: %w", err)
	}
	if string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" || int64(binary.LittleEndian.Uint32(header[4:8]))+8 != size {
		return nil, errors.New("WAV 文件头无效或文件不完整")
	}
	var formatOK bool
	wave := &reviewWave{file: file}
	for offset := int64(12); offset < size; {
		var chunk [8]byte
		if _, err := file.ReadAt(chunk[:], offset); err != nil {
			return nil, err
		}
		length := int64(binary.LittleEndian.Uint32(chunk[4:]))
		offset += int64(len(chunk))
		padded := length + length%2
		if padded > size-offset {
			return nil, errors.New("WAV 数据块不完整")
		}
		switch string(chunk[:4]) {
		case "fmt ":
			var format [16]byte
			if length < int64(len(format)) {
				return nil, errors.New("WAV 采样格式无效")
			}
			if _, err := file.ReadAt(format[:], offset); err != nil {
				return nil, err
			}
			if binary.LittleEndian.Uint16(format[:2]) != 1 || binary.LittleEndian.Uint16(format[2:4]) != 1 ||
				binary.LittleEndian.Uint32(format[4:8]) != reviewSampleRate || binary.LittleEndian.Uint32(format[8:12]) != reviewSampleRate*2 ||
				binary.LittleEndian.Uint16(format[12:14]) != 2 || binary.LittleEndian.Uint16(format[14:16]) != 16 {
				return nil, errors.New("融合音频必须为 16 kHz 单声道 16 位 PCM WAV")
			}
			formatOK = true
		case "data":
			if wave.dataOffset != 0 || length == 0 || length%2 != 0 {
				return nil, errors.New("WAV 没有有效的单个 PCM 数据块")
			}
			wave.dataOffset = offset
			wave.samples = length / 2
		}
		offset += padded
	}
	if !formatOK || wave.samples == 0 {
		return nil, errors.New("WAV 没有可读取的 PCM 音频")
	}
	return wave, nil
}

func (wave *reviewWave) cut(ctx context.Context, path string, start, end int64) error {
	if start < 0 || end <= start || end > wave.samples {
		return errors.New("融合音频中的转写时间范围无效")
	}
	output, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	length := (end - start) * 2
	header := reviewWAVHeader(uint32(length))
	_, err = output.Write(header[:])
	if err == nil {
		var size int64
		size, err = io.Copy(output, materialReader{ctx: ctx, Reader: io.NewSectionReader(wave.file, wave.dataOffset+start*2, length)})
		if err == nil && size != length {
			err = io.ErrUnexpectedEOF
		}
	}
	return errors.Join(err, output.Close())
}

func reviewWAVHeader(dataBytes uint32) [44]byte {
	var header [44]byte
	copy(header[:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], 36+dataBytes)
	copy(header[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], 1)
	binary.LittleEndian.PutUint32(header[24:28], reviewSampleRate)
	binary.LittleEndian.PutUint32(header[28:32], reviewSampleRate*2)
	binary.LittleEndian.PutUint16(header[32:34], 2)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], dataBytes)
	return header
}
