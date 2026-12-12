package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ci-trainer/internal/db"
	"ci-trainer/internal/fileio"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

const energyCacheHeaderSize = 72

var energyCacheMagic = [8]byte{'C', 'I', 'E', 'N', 'R', 'G', '0', '3'}

type cueAnalysisTask struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// AutoGenerateCuePoints analyzes the source audio and replaces the saved
// preset for both this session and its source material. Existing presets do
// not suppress this explicitly requested operation.
func (s *SegmentService) AutoGenerateCuePoints(sessionID string) ([]int64, error) {
	if !validID(sessionID) {
		return nil, errors.New("练习编号无效")
	}
	ctx, release, err := s.beginCueAnalysis(sessionID)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.autoGenerateCuePoints(ctx, sessionID)
}

// AutoMarkCuePoints remains as a compatibility alias for older Wails clients.
func (s *SegmentService) AutoMarkCuePoints(sessionID string) ([]int64, error) {
	return s.AutoGenerateCuePoints(sessionID)
}

func (s *SegmentService) beginCueAnalysis(sessionID string) (context.Context, func(), error) {
	for {
		w := s.w
		w.cueMu.Lock()
		if w.cueClosing || w.ctx.Err() != nil {
			w.cueMu.Unlock()
			return nil, nil, errors.New("应用正在关闭")
		}
		if existing := w.cueTasks[sessionID]; existing != nil {
			done := existing.done
			w.cueMu.Unlock()
			select {
			case <-done:
				continue
			case <-w.ctx.Done():
				return nil, nil, w.ctx.Err()
			}
		}
		ctx, cancel := context.WithCancel(w.ctx)
		task := &cueAnalysisTask{cancel: cancel, done: make(chan struct{})}
		w.cueTasks[sessionID] = task
		w.cueAnalysis.Add(1)
		w.cueMu.Unlock()
		return ctx, func() {
			cancel()
			w.cueMu.Lock()
			if w.cueTasks[sessionID] == task {
				delete(w.cueTasks, sessionID)
			}
			close(task.done)
			w.cueMu.Unlock()
			w.cueAnalysis.Done()
		}, nil
	}
}

func (s *SegmentService) CancelAutoMarkCuePoints(sessionID string) {
	if !validID(sessionID) {
		return
	}
	w := s.w
	w.cueMu.Lock()
	task := w.cueTasks[sessionID]
	if task != nil {
		task.cancel()
	}
	w.cueMu.Unlock()
	if task != nil {
		<-task.done
	}
}

func (s *SegmentService) autoGenerateCuePoints(ctx context.Context, sessionID string) ([]int64, error) {
	session, err := db.Session(ctx, s.w.db, sessionID)
	if err != nil {
		return nil, missing(err, "练习")
	}
	if session.DurationMs <= 0 {
		return nil, errors.New("原声时长无效，无法自动打点")
	}
	if session.PracticeMode == model.Simultaneous {
		return nil, errors.New("同传练习不使用交传打点")
	}
	if session.MaterialID != "" && !validID(session.MaterialID) {
		return nil, errors.New("素材编号无效")
	}

	readLockHeld := false
	if session.MaterialID != "" {
		if err := s.w.lockLibraryRead(ctx); err != nil {
			return nil, err
		}
		readLockHeld = true
	}
	defer func() {
		if readLockHeld {
			s.w.libraryRead.RUnlock()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := s.w.checkedSessionSource(session)
	if err != nil {
		return nil, fmt.Errorf("无法读取原练习素材: %w", err)
	}
	var energy []media.EnergyFrame
	if session.MaterialID != "" {
		energy, err = cachedMaterialEnergy(ctx, s.w.root, session.MaterialID, source, session.DurationMs, s.w.report)
	} else {
		energy, err = media.EnergyEnvelope(ctx, source)
	}
	if err != nil {
		return nil, err
	}
	points := media.SilenceCuePoints(energy, session.DurationMs)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateGeneratedCuePoints(points, session.DurationMs); err != nil {
		return nil, err
	}
	if points == nil {
		points = []int64{}
	}
	encoded, err := json.Marshal(points)
	if err != nil {
		return nil, err
	}
	// Material deletion takes files before the library write lock. Release the
	// library read lock before acquiring files for the database commit to keep
	// that lock order consistent and avoid deadlock with a concurrent purge.
	if readLockHeld {
		s.w.libraryRead.RUnlock()
		readLockHeld = false
	}
	return s.commitAutoCuePoints(ctx, session, string(encoded), points)
}

func validateGeneratedCuePoints(points []int64, durationMs int64) error {
	if durationMs <= 0 {
		return errors.New("原声时长无效，无法保存预设打点")
	}
	previous := int64(0)
	for _, point := range points {
		if point <= previous || point >= durationMs {
			return errors.New("自动打点结果必须严格位于原声时间轴内、升序且无重复")
		}
		previous = point
	}
	return nil
}

func (s *SegmentService) commitAutoCuePoints(ctx context.Context, session model.Session, encoded string, points []int64) ([]int64, error) {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current, err := db.Session(ctx, tx, session.ID)
	if err != nil {
		return nil, missing(err, "练习")
	}
	if current.MaterialID != session.MaterialID || current.DurationMs != session.DurationMs || current.PracticeMode != session.PracticeMode {
		return nil, errors.New("练习素材在自动打点期间发生变化，请重新尝试")
	}
	if session.MaterialID != "" {
		result, err := tx.ExecContext(ctx, `UPDATE materials SET cue_points_json=? WHERE id=?`, encoded, session.MaterialID)
		if err := changed(result, err, "原练习素材"); err != nil {
			return nil, err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET cue_points_json=? WHERE id=?`, encoded, session.ID)
	if err := changed(result, err, "练习"); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return points, nil
}

func cachedMaterialEnergy(ctx context.Context, dataDir, materialID, source string, durationMs int64, report func(error)) ([]media.EnergyFrame, error) {
	if !validID(materialID) || durationMs <= 0 {
		return nil, errors.New("自动打点素材参数无效")
	}
	cachePath := filepath.Join(dataDir, "cache", "energy", materialID+".bin")
	before, err := os.Stat(source)
	if err != nil {
		return nil, fmt.Errorf("检查原声文件: %w", err)
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("原声路径不是普通文件")
	}
	if cached, ok := readEnergyCache(cachePath, before, durationMs); ok {
		return cached, nil
	}
	energy, err := media.EnergyEnvelope(ctx, source)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	after, err := os.Stat(source)
	if err != nil {
		return nil, fmt.Errorf("复核原声文件: %w", err)
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, errors.New("素材在静音分析期间发生变化，请重新尝试")
	}
	if err := writeEnergyCache(cachePath, before, durationMs, energy); err != nil && report != nil {
		report(fmt.Errorf("保存能量缓存: %w", err))
	}
	return energy, nil
}

func readEnergyCache(path string, source os.FileInfo, durationMs int64) ([]media.EnergyFrame, bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) < energyCacheHeaderSize || !bytes.Equal(data[:8], energyCacheMagic[:]) {
		return nil, false
	}
	if int64(binary.LittleEndian.Uint64(data[8:16])) != source.Size() ||
		int64(binary.LittleEndian.Uint64(data[16:24])) != source.ModTime().UnixNano() ||
		int64(binary.LittleEndian.Uint64(data[24:32])) != durationMs {
		return nil, false
	}
	frames := binary.LittleEndian.Uint64(data[32:40])
	if frames == 0 || frames > uint64(^uint(0)>>1)/2 || frames*2 != uint64(len(data)-energyCacheHeaderSize) {
		return nil, false
	}
	digest := sha256.Sum256(data[energyCacheHeaderSize:])
	if !bytes.Equal(data[40:72], digest[:]) {
		return nil, false
	}
	energy := make([]media.EnergyFrame, int(frames))
	for i := range energy {
		energy[i] = media.EnergyFrame{RMSDB: int8(data[energyCacheHeaderSize+i*2]), PeakDB: int8(data[energyCacheHeaderSize+i*2+1])}
	}
	return energy, true
}

func writeEnergyCache(path string, source os.FileInfo, durationMs int64, energy []media.EnergyFrame) error {
	if len(energy) == 0 {
		return errors.New("能量包络为空")
	}
	data := make([]byte, energyCacheHeaderSize+len(energy)*2)
	copy(data[:8], energyCacheMagic[:])
	binary.LittleEndian.PutUint64(data[8:16], uint64(source.Size()))
	binary.LittleEndian.PutUint64(data[16:24], uint64(source.ModTime().UnixNano()))
	binary.LittleEndian.PutUint64(data[24:32], uint64(durationMs))
	binary.LittleEndian.PutUint64(data[32:40], uint64(len(energy)))
	for i, frame := range energy {
		data[energyCacheHeaderSize+i*2] = byte(frame.RMSDB)
		data[energyCacheHeaderSize+i*2+1] = byte(frame.PeakDB)
	}
	digest := sha256.Sum256(data[energyCacheHeaderSize:])
	copy(data[40:72], digest[:])
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return fileio.WriteAtomic(path, data)
}
