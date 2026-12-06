package service

import (
	"context"
	"errors"
	"fmt"

	"ci-trainer/internal/model"
)

// An idle engine still pins its installation, including memory-mapped weights.
// A busy slot has exactly one owner: the current review job.
type residentASR struct {
	info     model.ASRModelInfo
	engine   ASREngine
	release  func()
	busy     bool
	retiring bool
}

// borrowEngine takes ownership of the manager lease even when loading fails.
func (s *ReviewService) borrowEngine(ctx context.Context, info model.ASRModelInfo, release func()) (*residentASR, error) {
	s.residentMu.Lock()
	if err := ctx.Err(); err != nil {
		s.residentMu.Unlock()
		release()
		return nil, err
	}
	if current := s.resident; current != nil {
		if current.busy {
			s.residentMu.Unlock()
			release()
			return nil, errors.New("另一个复盘任务正在使用语音识别模型")
		}
		if !current.retiring && info.ID == current.info.ID && info.ModelDir == current.info.ModelDir {
			current.busy = true
			s.residentMu.Unlock()
			release() // The *resident* lease remains held.
			return current, nil
		}
		s.closeResidentLocked()
	}
	item := &residentASR{info: info, release: release, busy: true}
	s.resident = item
	s.residentMu.Unlock()

	var err error
	item.engine, err = s.newEngine(s.w.ctx, info.ID)
	if err == nil {
		err = item.engine.Load(ctx, info.ModelDir)
	}
	if err != nil {
		s.returnEngine(item, false)
		return nil, fmt.Errorf("加载 %s: %w", info.Name, err)
	}
	return item, nil
}

func (s *ReviewService) returnEngine(item *residentASR, keep bool) {
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	if keep && !item.retiring && s.w.ctx.Err() == nil && s.w.paths.ActiveASRModel() == item.info.ID {
		item.busy = false
		return
	}
	s.closeResidentLocked()
}

// Call from the model manager without its mutex held: retiring the engine
// closes the native process and only then releases its model-directory pin.
func (s *ReviewService) evictIdleModel(id string) {
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	if item := s.resident; item != nil && item.info.ID == id && !item.busy {
		s.closeResidentLocked()
	}
}

func (s *ReviewService) retireInactiveModel(_ string) {
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	// Notifications can arrive out of order when activation requests race.
	active := s.w.paths.ActiveASRModel()
	if item := s.resident; item != nil && item.info.ID != active {
		if item.busy {
			item.retiring = true
		} else {
			s.closeResidentLocked()
		}
	}
}

func (s *ReviewService) closeResidentLocked() {
	item := s.resident
	if item == nil {
		return
	}
	s.resident = nil
	defer item.release()
	if item.engine != nil {
		if err := item.engine.Close(); err != nil && s.w.ctx.Err() == nil {
			s.w.report(fmt.Errorf("释放语音识别模型: %w", err))
		}
	}
}
