package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

const maxRecordingBytes = 64 << 20
const maxInterpretationTailMs = 15_000

type SegmentService struct{ w *Workspace }

func NewSegmentService(w *Workspace) *SegmentService { return &SegmentService{w: w} }

func (s *SegmentService) SetCapturePending(pending bool) error {
	if pending {
		if _, err := media.Tool("ffmpeg"); err != nil {
			return err
		}
	}
	s.w.capturePending.Store(pending)
	return nil
}

func (s *SegmentService) ListSegments(sessionID string) ([]model.Segment, error) {
	segments, err := db.Segments(s.w.ctx, s.w.db, sessionID)
	for i := range segments {
		segments[i] = s.w.withSegmentPaths(segments[i])
	}
	return segments, err
}

func (s *SegmentService) RecordingURL(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("片段编号无效")
	}
	return s.w.mediaURL("recording", id), nil
}

func (s *SegmentService) GetCuePoints(sessionID string) ([]int64, error) {
	if !validID(sessionID) {
		return nil, errors.New("练习编号无效")
	}
	preset, err := s.w.sessionCuePointsJSON(s.w.ctx, s.w.db, sessionID)
	if err != nil {
		return nil, err
	}
	return decodeCuePoints(preset)
}

func (w *Workspace) sessionCuePointsJSON(ctx context.Context, q db.Reader, id string) (sql.NullString, error) {
	var preset sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT cue_points_json FROM sessions WHERE id=?`, id).Scan(&preset); err != nil {
		return preset, missing(err, "练习")
	}
	if preset.Valid {
		return preset, nil
	}
	data, err := os.ReadFile(filepath.Join(w.sessionDir(id), "cues.json"))
	if errors.Is(err, os.ErrNotExist) {
		return preset, nil
	}
	if err != nil {
		return preset, err
	}
	return sql.NullString{String: string(data), Valid: true}, nil
}

func decodeCuePoints(preset sql.NullString) ([]int64, error) {
	var times []int64
	if preset.Valid {
		if err := json.Unmarshal([]byte(preset.String), &times); err != nil {
			return nil, fmt.Errorf("无法读取预设打点: %w", err)
		}
	}
	if times == nil {
		return []int64{}, nil
	}
	return times, nil
}

func (s *SegmentService) SetCuePoints(sessionID string, times []int64) ([]int64, error) {
	if !validID(sessionID) {
		return nil, errors.New("练习编号无效")
	}
	if len(times) > 10000 {
		return nil, errors.New("预设打点数量过多")
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	session, err := db.Session(ctx, tx, sessionID)
	if err != nil {
		return nil, missing(err, "练习")
	}
	if session.PracticeMode == model.Simultaneous {
		return nil, errors.New("同传练习不使用交传打点")
	}
	for _, t := range times {
		if t <= 0 || t >= session.DurationMs {
			return nil, errors.New("预设打点必须位于原声开始和结束之间")
		}
	}
	times = append([]int64{}, times...)
	slices.Sort(times)
	times = slices.Compact(times)
	data, err := json.Marshal(times)
	if err != nil {
		return nil, err
	}
	preset := string(data)
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET cue_points_json=? WHERE id=?`, preset, sessionID); err != nil {
		return nil, err
	}
	if session.MaterialID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET cue_points_json=? WHERE id=?`, preset, session.MaterialID); err != nil {
			return nil, err
		}
	}
	return times, tx.Commit()
}

func (s *SegmentService) SaveRecording(sessionID string, startMs, endMs int64, wavBase64 string) (model.Segment, error) {
	return s.saveRecording(sessionID, model.Consecutive, startMs, endMs, wavBase64)
}

func (s *SegmentService) SaveSimultaneousRecording(sessionID string, startMs, endMs int64, wavBase64 string) (model.Segment, error) {
	return s.saveRecording(sessionID, model.Simultaneous, startMs, endMs, wavBase64)
}

func decodeRecording(wavBase64 string) ([]byte, int, error) {
	if len(wavBase64) > base64.StdEncoding.EncodedLen(maxRecordingBytes) {
		return nil, 0, errors.New("单次录音传输超过 64 MiB")
	}
	wav, err := base64.StdEncoding.DecodeString(wavBase64)
	if err != nil || len(wav) > maxRecordingBytes {
		return nil, 0, errors.New("录音传输不完整或过大")
	}
	return media.RecordingPCM(wav)
}

func (s *SegmentService) saveRecording(sessionID, mode string, startMs, endMs int64, wavBase64 string) (model.Segment, error) {
	if !validID(sessionID) || startMs < 0 || endMs <= startMs {
		return model.Segment{}, errors.New("录音对应的原文时间范围无效")
	}
	pcm, rate, err := decodeRecording(wavBase64)
	if err != nil {
		return model.Segment{}, err
	}
	samples := int64(len(pcm)) / media.PCMFrameBytes
	samplesPerMs := int64(rate / 1000)
	durationMs := max(int64(1), samples/samplesPerMs)
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Segment{}, err
	}
	defer tx.Rollback()
	session, err := db.Session(ctx, tx, sessionID)
	if err != nil {
		return model.Segment{}, missing(err, "练习")
	}
	if session.PracticeMode != mode {
		return model.Segment{}, errors.New("录音模式与练习不匹配，请重新打开练习")
	}
	if endMs > session.DurationMs {
		return model.Segment{}, errors.New("片段结束时间超过原声时长")
	}
	var lastID string
	var lastSeq int
	var lastStart, lastEnd int64
	err = tx.QueryRowContext(ctx, `SELECT id,seq_index,source_start_ms,source_end_ms FROM segments
		WHERE session_id=? ORDER BY seq_index DESC LIMIT 1`, sessionID).Scan(&lastID, &lastSeq, &lastStart, &lastEnd)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return model.Segment{}, err
	}
	// A retry after an IPC error returns the previously committed recording.
	if lastID != "" && startMs == lastStart && endMs == lastEnd {
		segment, err := db.Segment(ctx, tx, lastID)
		return s.w.withSegmentPaths(segment), err
	}
	if session.Status == "completed" {
		return model.Segment{}, errors.New("本次练习已完成")
	}
	if startMs < lastEnd {
		return model.Segment{}, errors.New("本段与已保存的原文时间范围重叠")
	}
	if mode == model.Simultaneous {
		// Every capture checkpoint is on the source clock. Only the final one
		// may carry a short interpreting tail after the original has ended.
		span := endMs - startMs
		if lastID != "" && startMs != lastEnd {
			return model.Segment{}, errors.New("同传录音需要紧接上次保存的位置")
		}
		if samples%samplesPerMs != 0 || durationMs < span ||
			(durationMs > span && (endMs != session.DurationMs || durationMs-span > maxInterpretationTailMs)) {
			return model.Segment{}, errors.New("同传录音时长与原文播放区间不一致")
		}
	}
	if draft, err := s.readDraft(tx, sessionID); err != nil {
		return model.Segment{}, err
	} else if draft != nil {
		return model.Segment{}, errors.New("请先处理上次中断的录音")
	}
	return s.commitRecording(tx, session, uuid.NewString(), lastSeq+1, startMs, endMs, durationMs, func(path string) error {
		return media.EncodeRecording(ctx, path, bytes.NewReader(pcm), rate)
	})
}

// Only publish the segment after the final MP3 has been synced and renamed.
func (s *SegmentService) commitRecording(tx *sql.Tx, session model.Session, id string, seq int, startMs, endMs, durationMs int64, write func(string) error) (model.Segment, error) {
	ctx, sessionID := s.w.ctx, session.ID
	created := time.Now().UTC()
	dir := s.w.sessionDir(sessionID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return model.Segment{}, err
	}
	storedPath := recordingStoredPath(sessionID, seq)
	path := filepath.Join(s.w.root, filepath.FromSlash(storedPath))
	if _, err := tx.ExecContext(ctx, `INSERT INTO segments
		(id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path,target_duration_ms,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, id, sessionID, seq, startMs, endMs, storedPath, durationMs, created); err != nil {
		return model.Segment{}, err
	}
	status := "practicing"
	if endMs == session.DurationMs {
		status = "completed"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET status=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, status, sessionID); err != nil {
		return model.Segment{}, err
	}
	if err := write(path); err != nil {
		return model.Segment{}, fmt.Errorf("保存录音文件: %w", err)
	}
	if err := tx.Commit(); err != nil {
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, loadedErr := db.Segment(checkCtx, s.w.db, id); errors.Is(loadedErr, sql.ErrNoRows) {
			if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				s.w.report(removeErr)
			}
		}
		return model.Segment{}, err
	}
	return model.Segment{
		ID: id, SessionID: sessionID, SeqIndex: seq, SourceStartMs: startMs, SourceEndMs: endMs,
		TargetAudioPath: path, TargetDurationMs: durationMs, ASRStatus: "pending", CreatedAt: created,
	}, nil
}
