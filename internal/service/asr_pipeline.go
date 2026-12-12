package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/model"
)

const (
	reviewMergePercent     = 20
	reviewProgressInterval = 100 * time.Millisecond
)

type reviewJob struct {
	sessionID string
	cancel    context.CancelFunc
	done      chan struct{}
}

type ReviewService struct {
	w            *Workspace
	acquireModel func() (model.ASRModelInfo, func(), error)
	newEngine    func(context.Context, string) (ASREngine, error)
	mu           sync.Mutex
	job          *reviewJob
	progress     map[string]model.ReviewProgress
	lastEmit     time.Time
	residentMu   sync.Mutex
	resident     *residentASR
}

func NewReviewService(w *Workspace) *ReviewService {
	return &ReviewService{
		w: w,
		acquireModel: func() (model.ASRModelInfo, func(), error) {
			return w.models.acquireActive()
		},
		newEngine: newASREngine,
		progress:  make(map[string]model.ReviewProgress),
	}
}

func (s *ReviewService) ProcessSessionForReview(sessionID string) error {
	if !validID(sessionID) {
		return errors.New("练习编号无效")
	}
	// Serialize job registration with session deletion and the Studio's cancel call.
	s.w.files.Lock()
	defer s.w.files.Unlock()
	if err := s.w.ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	running := s.job
	s.mu.Unlock()
	if running != nil {
		if running.sessionID == sessionID {
			return nil
		}
		return errors.New("另一场练习正在生成复盘，请稍后重试")
	}
	session, err := db.Session(s.w.ctx, s.w.db, sessionID)
	if err != nil {
		return missing(err, "练习")
	}
	if session.Status != "completed" {
		return errors.New("请先结束练习，再生成原译融合音频并识别")
	}
	segments, err := db.Segments(s.w.ctx, s.w.db, sessionID)
	if err != nil {
		return err
	}
	if len(segments) == 0 {
		return errors.New("此练习没有可用于复盘的片段")
	}
	ctx, cancel := context.WithCancel(s.w.ctx)
	job := &reviewJob{sessionID: sessionID, cancel: cancel, done: make(chan struct{})}
	state := model.ReviewProgress{SessionID: sessionID, Stage: "merging_audio", TotalSegments: len(segments)}
	s.mu.Lock()
	s.job = job
	s.progress[sessionID] = state
	s.lastEmit = time.Now()
	s.mu.Unlock()
	go s.process(ctx, job, session, segments, state)
	return nil
}

func (s *ReviewService) GetReviewProgress(sessionID string) (model.ReviewProgress, error) {
	if !validID(sessionID) {
		return model.ReviewProgress{}, errors.New("练习编号无效")
	}
	ctx := s.w.ctx
	session, err := db.Session(ctx, s.w.db, sessionID)
	if err != nil {
		return model.ReviewProgress{}, missing(err, "练习")
	}
	s.mu.Lock()
	state, ok := s.progress[sessionID]
	s.mu.Unlock()
	if ok {
		if state.Stage != "completed" {
			return state, nil
		}
		// The audio commit may have followed the first session read.
		session.MergedAudioPath = state.MergedAudioPath
	}
	segments, err := db.Segments(ctx, s.w.db, sessionID)
	if err != nil {
		return model.ReviewProgress{}, err
	}
	state = model.ReviewProgress{SessionID: sessionID, Stage: "idle", TotalSegments: len(segments)}
	wave, err := s.w.cachedReviewAudio(session, segments)
	if err != nil {
		return state, nil
	}
	wave.file.Close()
	state.MergedAudioPath = s.w.resolvedMergedPath(session)
	state.Percent = reviewMergePercent
	if err := s.w.db.QueryRowContext(ctx, `SELECT review_model_id,review_model_name FROM sessions WHERE id=?`, sessionID).
		Scan(&state.ModelID, &state.ModelName); err != nil {
		return state, missing(err, "练习")
	}
	if state.ModelID != "" {
		state.Stage = "completed"
		state.CompletedSegments = len(segments)
		state.Percent = 100
	}
	return state, nil
}

func (s *ReviewService) CancelReviewProcessing() error {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	s.cancelJob("")
	return nil
}

func (s *ReviewService) cancelSession(sessionID string) {
	s.cancelJob(sessionID)
	s.mu.Lock()
	delete(s.progress, sessionID)
	s.mu.Unlock()
}

func (s *ReviewService) close() {
	_ = s.CancelReviewProcessing()
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	s.closeResidentLocked()
}

func (s *ReviewService) cancelJob(sessionID string) {
	s.mu.Lock()
	job := s.job
	if job != nil && (sessionID == "" || job.sessionID == sessionID) {
		job.cancel()
	} else {
		job = nil
	}
	s.mu.Unlock()
	if job != nil {
		<-job.done
	}
}

func (s *ReviewService) publish(state model.ReviewProgress) {
	if s.recordProgress(state, time.Now()) {
		s.w.emit("review:progress", state)
	}
}

func (s *ReviewService) recordProgress(state model.ReviewProgress, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, known := s.progress[state.SessionID]
	s.progress[state.SessionID] = state
	send := !known || previous.Stage != state.Stage || now.Sub(s.lastEmit) >= reviewProgressInterval
	if send {
		s.lastEmit = now
	}
	return send
}

func (s *ReviewService) process(ctx context.Context, job *reviewJob, session model.Session, segments []model.Segment, state model.ReviewProgress) {
	s.w.emit("review:progress", state)
	if err := s.run(ctx, session, segments, &state); err != nil {
		if ctx.Err() != nil {
			state.Stage = "canceled"
		} else {
			state.Stage = "error"
			state.ErrorMsg = err.Error()
		}
	}
	job.cancel()
	s.mu.Lock()
	s.progress[state.SessionID] = state
	s.job = nil
	close(job.done)
	s.mu.Unlock()
	s.w.emit("review:progress", state)
}

func (s *ReviewService) run(ctx context.Context, session model.Session, segments []model.Segment, state *model.ReviewProgress) error {
	wave, err := s.mergeAudio(ctx, session, segments, func(merged int) {
		state.Percent = (reviewMergePercent - 1) * merged / len(segments)
		s.publish(*state)
	})
	if err != nil {
		return err
	}
	defer wave.file.Close()
	state.MergedAudioPath = wave.file.Name()
	state.Percent = reviewMergePercent
	if err := ctx.Err(); err != nil {
		return err
	}
	info, release, err := s.acquireModel()
	if errors.Is(err, errNoActiveASRModel) {
		state.Stage = "awaiting_model"
		return nil
	}
	if err != nil {
		return err
	}
	state.ModelID, state.ModelName = info.ID, info.Name
	state.Stage = "transcribing"
	s.publish(*state)
	resident, err := s.borrowEngine(ctx, info, release)
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		s.returnEngine(resident, keep && ctx.Err() == nil)
	}()
	if wave.compressed {
		decoded, err := wave.decodeForASR(ctx)
		if err != nil {
			return err
		}
		defer os.Remove(decoded.file.Name())
		defer decoded.file.Close()
		wave = decoded
	}
	if err := s.transcribe(ctx, wave, resident.engine, segments, state); err != nil {
		return err
	}
	result, err := s.w.db.ExecContext(ctx, `UPDATE sessions SET review_model_id=?,review_model_name=? WHERE id=? AND status='completed'`, info.ID, info.Name, session.ID)
	if err := changed(result, err, "已完成的练习"); err != nil {
		return err
	}
	state.Stage = "completed"
	state.Percent = 100
	keep = true
	return nil
}

func (s *ReviewService) transcribe(ctx context.Context, wave *reviewWave, engine ASREngine, segments []model.Segment, state *model.ReviewProgress) error {
	recognize := func(start, end int64) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		clip, err := wave.clip(start, end)
		if err != nil {
			return "", err
		}
		text, err := engine.Transcribe(ctx, clip)
		return strings.TrimSpace(text), err
	}
	var start int64
	for i, segment := range segments {
		source, err := recognize(start, segment.MergedSourceEndSample)
		if err != nil {
			return fmt.Errorf("识别片段 %d 原文: %w", segment.SeqIndex, err)
		}
		target, err := recognize(segment.MergedSourceEndSample, segment.MergedTargetEndSample)
		if err != nil {
			return fmt.Errorf("识别片段 %d 译文: %w", segment.SeqIndex, err)
		}
		updated, err := s.storeTranscription(ctx, segment, source, target, i == 0)
		if err != nil {
			return err
		}
		s.w.emit("asr:updated", updated)
		state.CompletedSegments = i + 1
		state.Percent = reviewMergePercent + (99-reviewMergePercent)*state.CompletedSegments/len(segments)
		s.publish(*state)
		start = segment.MergedTargetEndSample
	}
	return nil
}

func (s *ReviewService) storeTranscription(ctx context.Context, segment model.Segment, source, target string, first bool) (model.Segment, error) {
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Segment{}, err
	}
	defer tx.Rollback()
	if first {
		// Once the first replacement commits, a previous full run no longer describes the session.
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET review_model_id='',review_model_name='' WHERE id=?`, segment.SessionID); err != nil {
			return model.Segment{}, err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE segments SET source_text=?,target_text=?,asr_status='done',
		ai_feedback_json=CASE WHEN COALESCE(source_text,'')<>? OR COALESCE(target_text,'')<>? THEN '' ELSE ai_feedback_json END
		WHERE id=? AND session_id=?`, source, target, source, target, segment.ID, segment.SessionID)
	if err := changed(result, err, "用于复盘的片段"); err != nil {
		return model.Segment{}, err
	}
	updated, err := db.Segment(ctx, tx, segment.ID)
	if err != nil {
		return model.Segment{}, err
	}
	return s.w.withSegmentPaths(updated), tx.Commit()
}
