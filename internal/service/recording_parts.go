package service

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

// Each published receipt names a durable sequence of MP3 files. Its sample
// count excludes encoder delay and padding. Drafts never enter review as clips.
type RecordingDraft struct {
	ID      string `json:"id"`
	Start   int64  `json:"start"`
	End     int64  `json:"end"`
	Parts   int    `json:"parts"`
	Samples int64  `json:"samples"`
	seq     int
	hash    []byte
}

func (s *SegmentService) readDraft(q db.Reader, sessionID string) (*RecordingDraft, error) {
	var d RecordingDraft
	err := q.QueryRowContext(s.w.ctx, `SELECT id,source_start_ms,source_end_ms,parts,samples,seq_index,last_hash
		FROM recording_drafts WHERE session_id=?`, sessionID).Scan(&d.ID, &d.Start, &d.End, &d.Parts, &d.Samples, &d.seq, &d.hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !validID(d.ID) || d.seq <= 0 || d.Parts <= 0 || d.Parts > 100000 || d.Samples <= 0 {
		return nil, errors.New("本地分片录音记录损坏")
	}
	return &d, nil
}

func (s *SegmentService) GetRecordingDraft(sessionID string) (*RecordingDraft, error) {
	if !validID(sessionID) {
		return nil, errors.New("练习编号无效")
	}
	return s.readDraft(s.w.db, sessionID)
}

func (s *SegmentService) AppendRecordingPart(sessionID, id string, start, end int64, part int, encoded string) error {
	if !validID(sessionID) || !validID(id) || part < 1 || part > 100000 || start < 0 || end <= start {
		return errors.New("分片录音参数无效")
	}
	pcm, rate, err := decodeRecording(encoded)
	if err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(encoded))
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d, err := s.readDraft(tx, sessionID)
	if err != nil {
		return err
	}
	if d == nil {
		if part != 1 {
			return errors.New("未找到前一录音分片")
		}
		session, err := db.Session(ctx, tx, sessionID)
		if err != nil {
			return missing(err, "练习")
		}
		if session.PracticeMode != model.Consecutive || session.Status == "completed" || end > session.DurationMs {
			return errors.New("此练习不能保存该交传录音")
		}
		var seq int
		var lastEnd int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq_index),0),COALESCE(MAX(source_end_ms),0)
			FROM segments WHERE session_id=?`, sessionID).Scan(&seq, &lastEnd); err != nil {
			return err
		}
		if start < lastEnd {
			return errors.New("录音与已保存的原文时间范围重叠")
		}
		d = &RecordingDraft{ID: id, Start: start, End: end, seq: seq + 1}
	} else if d.ID != id || d.Start != start || d.End != end {
		return errors.New("已有其他未完成的录音，请先处理")
	}
	if part == d.Parts && bytes.Equal(hash[:], d.hash) {
		return nil // The previous IPC reply was lost.
	}
	if part != d.Parts+1 {
		return errors.New("录音分片顺序或内容不一致")
	}
	total := d.Samples + int64(len(pcm)/media.PCMFrameBytes)*int64(media.CaptureRate/rate)
	if _, err := tx.ExecContext(ctx, `INSERT INTO recording_drafts
		(session_id,id,seq_index,source_start_ms,source_end_ms,parts,samples,last_hash)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET
		parts=excluded.parts,samples=excluded.samples,last_hash=excluded.last_hash`,
		sessionID, id, d.seq, start, end, part, total, hash[:]); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET status='practicing',updated_at=CURRENT_TIMESTAMP WHERE id=?`, sessionID); err != nil {
		return err
	}
	if err := os.MkdirAll(s.w.sessionDir(sessionID), 0700); err != nil {
		return err
	}
	if err := media.EncodeRecording(ctx, s.partPath(sessionID, id, part), bytes.NewReader(pcm), rate); err != nil {
		return fmt.Errorf("保存录音分片: %w", err)
	}
	return tx.Commit()
}

func (s *SegmentService) partPath(sessionID, id string, part int) string {
	return filepath.Join(s.w.sessionDir(sessionID), fmt.Sprintf(".take-%s-%06d.mp3", id, part))
}

func (s *SegmentService) removeParts(sessionID, id string, count int) error {
	var first error
	for i := 1; i <= count; i++ {
		if err := os.Remove(s.partPath(sessionID, id, i)); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

func (s *SegmentService) FinishRecordingParts(sessionID, id string, parts int) (model.Segment, error) {
	if !validID(sessionID) || !validID(id) || parts < 1 {
		return model.Segment{}, errors.New("录音分片编号无效")
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Segment{}, err
	}
	defer tx.Rollback()
	d, err := s.readDraft(tx, sessionID)
	if err != nil {
		return model.Segment{}, err
	}
	if d == nil {
		saved, err := db.Segment(ctx, tx, id)
		if err == nil && saved.SessionID == sessionID {
			return s.w.withSegmentPaths(saved), nil
		}
		return model.Segment{}, errors.New("未找到待合并的录音")
	}
	session, err := db.Session(ctx, tx, sessionID)
	if err != nil {
		return model.Segment{}, missing(err, "练习")
	}
	if d.ID != id || d.Parts != parts || session.Status != "practicing" || session.PracticeMode != model.Consecutive {
		return model.Segment{}, errors.New("录音分片尚未保存完整")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recording_drafts WHERE session_id=?`, sessionID); err != nil {
		return model.Segment{}, err
	}
	duration := max(int64(1), d.Samples/(media.CaptureRate/1000))
	saved, err := s.commitRecording(tx, session, id, d.seq, d.Start, d.End, duration, func(dest string) error {
		paths := make([]string, d.Parts)
		for i := range paths {
			paths[i] = s.partPath(sessionID, id, i+1)
		}
		return media.JoinMP3(ctx, dest, paths, d.Samples)
	})
	if err == nil {
		if cleanup := s.removeParts(sessionID, id, d.Parts); cleanup != nil {
			s.w.report(cleanup)
		}
	}
	return saved, err
}

func (s *SegmentService) DiscardRecordingParts(sessionID, id string) error {
	if !validID(sessionID) || !validID(id) {
		return errors.New("录音分片编号无效")
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d, err := s.readDraft(tx, sessionID)
	if err != nil || d == nil {
		return err // Never remove an already committed recording.
	}
	if d.ID != id {
		return errors.New("待丢弃的录音已改变")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recording_drafts WHERE session_id=?`, sessionID); err != nil {
		return err
	}
	if d.seq == 1 {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET status='draft' WHERE id=?`, sessionID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.removeParts(sessionID, id, d.Parts)
}
