package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const mediaPatterns = "*.mp3;*.wav;*.wave;*.m4a;*.m4b;*.flac;*.ogg;*.oga;*.opus;*.aac;*.wma;*.aif;*.aiff;*.aifc;*.alac;*.amr;*.au;*.caf;*.ape;*.ac3;*.eac3;*.mka;*.mp2;*.ra;*.weba;*.wv;" +
	"*.mp4;*.m4v;*.mkv;*.webm;*.mov;*.avi;*.wmv;*.mpeg;*.mpg;*.mpe;*.ts;*.m2ts;*.mts;*.vob;*.flv;*.f4v;*.3gp;*.3g2;*.ogv;*.asf;*.rm;*.rmvb;*.mxf;*.divx"

var errOriginalMaterialDeleted = errors.New("原素材已被彻底删除，无法重新练习")

type SessionService struct {
	w         *Workspace
	previews  chan struct{}
	waveMu    sync.Mutex
	waveforms map[string]*waveformTask
}

func NewSessionService(w *Workspace) *SessionService {
	return &SessionService{w: w, previews: make(chan struct{}, 1), waveforms: make(map[string]*waveformTask)}
}

type waveformTask struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *SessionService) PickMedia() (string, error) {
	return runtime.OpenFileDialog(s.w.wails, runtime.OpenDialogOptions{
		Title:   "选择口译练习素材",
		Filters: []runtime.FileFilter{{DisplayName: "音频和视频", Pattern: mediaPatterns}},
	})
}

func (s *SessionService) CreateSession(path string) (model.Session, error) {
	return s.CreateSessionInMode(path, model.Consecutive)
}

func checkPracticeMode(mode string) error {
	if mode != model.Consecutive && mode != model.Simultaneous {
		return errors.New("请选择交替传译或同声传译")
	}
	return nil
}

func (s *SessionService) CreateSessionInMode(path, mode string) (model.Session, error) {
	if err := checkPracticeMode(mode); err != nil {
		return model.Session{}, err
	}
	material, err := NewMaterialService(s.w).ImportMaterial(path, "")
	if err != nil {
		return model.Session{}, err
	}
	return s.CreateSessionFromMaterialInMode(material.ID, mode)
}

func (s *SessionService) CreateSessionFromMaterial(materialID string) (model.Session, error) {
	return s.CreateSessionFromMaterialInMode(materialID, model.Consecutive)
}

func (s *SessionService) CreateSessionFromMaterialInMode(materialID, mode string) (model.Session, error) {
	if err := checkPracticeMode(mode); err != nil {
		return model.Session{}, err
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Session{}, err
	}
	defer tx.Rollback()
	material, err := materialForPractice(ctx, tx, materialID)
	if err != nil {
		return model.Session{}, err
	}
	path, err := s.w.checkedSessionSource(model.Session{MaterialID: material.ID, MediaPath: material.MediaPath})
	if err != nil {
		return model.Session{}, errors.New("无法读取此素材的本地文件，请重新导入")
	}
	var cues sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT cue_points_json FROM materials WHERE id=?`, material.ID).Scan(&cues); err != nil {
		return model.Session{}, err
	}
	title := strings.TrimSuffix(material.Name, filepath.Ext(material.Name))
	if strings.TrimSpace(title) == "" {
		title = material.Name
	}
	return createPracticeSession(ctx, tx, model.Session{
		Title: title, MaterialID: material.ID, MediaPath: path, MediaType: material.MediaType, DurationMs: material.DurationMs, PracticeMode: mode,
	}, cues)
}

func (s *SessionService) RestartPractice(sessionID string) (model.Session, error) {
	return s.restartPractice(sessionID, "")
}

func (s *SessionService) RestartPracticeInMode(sessionID, mode string) (model.Session, error) {
	if err := checkPracticeMode(mode); err != nil {
		return model.Session{}, err
	}
	return s.restartPractice(sessionID, mode)
}

func (s *SessionService) restartPractice(sessionID, mode string) (model.Session, error) {
	if !validID(sessionID) {
		return model.Session{}, errors.New("练习编号无效")
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Session{}, err
	}
	defer tx.Rollback()
	source, err := db.Session(ctx, tx, sessionID)
	if err != nil {
		return model.Session{}, missing(err, "练习")
	}
	if source.Status != "completed" {
		return model.Session{}, errors.New("只有已完成的练习可以重新练习")
	}
	if mode != "" {
		source.PracticeMode = mode
	}
	var cues sql.NullString
	unavailable := errors.New("原声文件已不在本机，无法重新练习")
	if source.MaterialID != "" {
		// A soft-deleted material still owns its file. Reading it does not restore it.
		err := tx.QueryRowContext(ctx, `SELECT media_type,duration_ms,cue_points_json FROM materials WHERE id=?`, source.MaterialID).
			Scan(&source.MediaType, &source.DurationMs, &cues)
		if errors.Is(err, sql.ErrNoRows) {
			return model.Session{}, errOriginalMaterialDeleted
		}
		if err != nil {
			return model.Session{}, err
		}
		unavailable = errOriginalMaterialDeleted
	}
	source.MediaPath, err = s.w.checkedSessionSource(source)
	if errors.Is(err, errOriginalMaterialDeleted) {
		return model.Session{}, errOriginalMaterialDeleted
	}
	if errors.Is(err, os.ErrNotExist) {
		return model.Session{}, unavailable
	}
	if err != nil {
		return model.Session{}, fmt.Errorf("无法读取原声文件: %w", err)
	}
	if !cues.Valid {
		cues, err = s.w.sessionCuePointsJSON(ctx, tx, sessionID)
		if err != nil {
			return model.Session{}, err
		}
	}
	return createPracticeSession(ctx, tx, source, cues)
}

func createPracticeSession(ctx context.Context, tx *sql.Tx, source model.Session, cues sql.NullString) (model.Session, error) {
	if _, err := decodeCuePoints(cues); err != nil {
		return model.Session{}, err
	}
	id := uuid.NewString()
	storedSource := source.MediaPath
	if source.MaterialID != "" {
		storedSource = "" // The material identity, not its previous location, is durable.
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (id,title,media_path,media_type,duration_ms,material_id,cue_points_json,practice_mode)
		VALUES (?,?,?,?,?,?,?,?)`, id, source.Title, storedSource, source.MediaType, source.DurationMs, source.MaterialID, cues, source.PracticeMode); err != nil {
		return model.Session{}, err
	}
	session, err := db.Session(ctx, tx, id)
	if err != nil {
		return model.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Session{}, err
	}
	session.MediaPath = source.MediaPath
	return session, nil
}

// A draft may switch modes without duplicating the material or losing preset cues.
// The first recording permanently fixes the meaning of its time intervals.
func (s *SessionService) SetDraftPracticeMode(id, mode string) (model.Session, error) {
	if !validID(id) {
		return model.Session{}, errors.New("练习编号无效")
	}
	if err := checkPracticeMode(mode); err != nil {
		return model.Session{}, err
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	result, err := s.w.db.ExecContext(s.w.ctx, `UPDATE sessions SET practice_mode=?,updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND status='draft' AND NOT EXISTS (SELECT 1 FROM segments WHERE session_id=?)`, mode, id, id)
	if err != nil {
		return model.Session{}, err
	}
	if count, err := result.RowsAffected(); err != nil {
		return model.Session{}, err
	} else if count != 1 {
		return model.Session{}, errors.New("只有尚未录音的练习可以切换模式")
	}
	return s.GetSession(id)
}

func (s *SessionService) GetSession(id string) (model.Session, error) {
	session, err := db.Session(s.w.ctx, s.w.db, id)
	if err != nil {
		return session, missing(err, "练习")
	}
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	return s.w.withSessionPaths(session), nil
}

func (s *SessionService) SourceURL(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("练习编号无效")
	}
	session, err := db.Session(s.w.ctx, s.w.db, id)
	if err != nil {
		return "", missing(err, "练习")
	}
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	path, err := s.w.checkedSessionSource(session)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errOriginalMaterialDeleted) {
		return "", errors.New("原声文件已不在本机。可以在复盘中回听已保存的译文。")
	}
	if err != nil {
		return "", errors.New("无法读取原声文件")
	}
	original, err := os.Stat(path)
	if err != nil {
		return "", errors.New("无法读取原声文件")
	}
	if cached, err := os.Stat(filepath.Join(s.w.sessionDir(id), previewName(session.MediaType))); err == nil && cached.Size() > 0 && !original.ModTime().After(cached.ModTime()) {
		return s.w.mediaURL("preview", id), nil
	}
	return s.w.mediaURL("source", id), nil
}

func (s *SessionService) ListSessions() ([]model.SessionSummary, error) {
	return s.sessionPaths(db.Sessions(s.w.ctx, s.w.db))
}

func (s *SessionService) ListMaterialSessions(materialID string) ([]model.SessionSummary, error) {
	if !validID(materialID) {
		return nil, errors.New("素材编号无效")
	}
	return s.sessionPaths(db.MaterialSessions(s.w.ctx, s.w.db, materialID))
}

func (s *SessionService) sessionPaths(sessions []model.SessionSummary, err error) ([]model.SessionSummary, error) {
	if err != nil {
		return nil, err
	}
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	for i := range sessions {
		sessions[i].Session = s.w.withSessionPaths(sessions[i].Session)
	}
	return sessions, nil
}

func (s *SessionService) FinishSession(id string) (model.Session, error) {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	result, err := s.w.db.ExecContext(s.w.ctx, `UPDATE sessions SET status='completed',updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND EXISTS (SELECT 1 FROM segments WHERE session_id=?)
		AND NOT EXISTS (SELECT 1 FROM recording_drafts WHERE session_id=?)`, id, id, id)
	if err := changed(result, err, "练习或可完成的录音片段"); err != nil {
		return model.Session{}, err
	}
	return s.GetSession(id)
}

func (s *SessionService) DeleteSession(id string) error {
	if !validID(id) {
		return errors.New("练习编号无效")
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	if s.w.review != nil {
		s.w.review.cancelSession(id)
	}
	result, err := s.w.db.ExecContext(s.w.ctx, `DELETE FROM sessions WHERE id=?`, id)
	if err := changed(result, err, "练习"); err != nil {
		return err
	}
	if err := os.RemoveAll(s.w.sessionDir(id)); err != nil {
		return fmt.Errorf("练习已删除，但无法清理部分本地录音或缓存: %w", err)
	}
	return nil
}

func (s *SessionService) Waveform(id string) ([]float32, error) {
	ctx, cancel := context.WithTimeout(s.w.ctx, 15*time.Minute)
	task := &waveformTask{cancel: cancel, done: make(chan struct{})}
	s.waveMu.Lock()
	previous := s.waveforms[id]
	s.waveforms[id] = task
	s.waveMu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	defer func() {
		cancel()
		s.waveMu.Lock()
		if s.waveforms[id] == task {
			delete(s.waveforms, id)
		}
		close(task.done)
		s.waveMu.Unlock()
	}()
	session, err := db.Session(ctx, s.w.db, id)
	if err != nil {
		return nil, missing(err, "练习")
	}
	if err := s.w.lockLibraryRead(ctx); err != nil {
		return nil, err
	}
	defer s.w.libraryRead.RUnlock()
	path, err := s.w.checkedSessionSource(session)
	if err != nil {
		return nil, fmt.Errorf("无法读取原声文件: %w", err)
	}
	if session.MaterialID != "" {
		energy, err := cachedMaterialEnergy(ctx, s.w.root, session.MaterialID, path, session.DurationMs, s.w.report)
		if err != nil {
			return nil, err
		}
		return media.EnergyPeaks(energy, session.DurationMs, 4000)
	}
	return media.Peaks(ctx, path, session.DurationMs, 4000)
}

func (s *SessionService) CancelWaveform(id string) {
	s.waveMu.Lock()
	task := s.waveforms[id]
	if task != nil {
		task.cancel()
	}
	s.waveMu.Unlock()
	if task != nil {
		<-task.done
	}
}

func (s *SessionService) CompatibleSource(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("练习编号无效")
	}
	ctx, cancel := context.WithTimeout(s.w.ctx, 30*time.Minute)
	defer cancel()
	select {
	case s.previews <- struct{}{}:
		defer func() { <-s.previews }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	session, err := db.Session(ctx, s.w.db, id)
	if err != nil {
		return "", missing(err, "练习")
	}
	name := previewName(session.MediaType)
	dir := s.w.sessionDir(id)
	destination := filepath.Join(dir, name)
	staged, err := s.stageCompatibleSource(ctx, session, destination)
	if err != nil {
		return "", err
	}
	if staged == "" {
		return s.w.mediaURL("preview", id), nil
	}
	defer os.Remove(staged)
	s.w.files.Lock()
	defer s.w.files.Unlock()
	if _, err := db.Session(ctx, s.w.db, id); err != nil {
		return "", missing(err, "练习")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := os.Rename(staged, destination); err != nil {
		return "", err
	}
	return s.w.mediaURL("preview", id), nil
}

func (s *SessionService) stageCompatibleSource(ctx context.Context, session model.Session, destination string) (string, error) {
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	path, err := s.w.checkedSessionSource(session)
	if err != nil {
		return "", fmt.Errorf("无法读取原声文件: %w", err)
	}
	if cached, err := os.Stat(destination); err == nil && cached.Size() > 0 {
		if original, err := os.Stat(path); err == nil && !original.ModTime().After(cached.ModTime()) {
			return "", nil
		}
	}
	// Keep a long transcode out of the session mutation lock.
	file, err := os.CreateTemp(s.w.root, ".preview-*")
	if err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	if err := media.Compatible(ctx, path, session.MediaType, file.Name()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func previewName(mediaType string) string {
	if mediaType == "video" {
		return "preview.mp4"
	}
	return "preview.mp3"
}
