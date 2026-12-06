package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const mediaPatterns = "*.mp3;*.wav;*.m4a;*.flac;*.mp4;*.mkv;*.webm;*.mov;*.ogg;*.aac;*.opus"

var errOriginalMaterialDeleted = errors.New("原素材已被彻底删除，无法重新练习")

type SessionService struct {
	w        *Workspace
	previews chan struct{}
}

func NewSessionService(w *Workspace) *SessionService {
	return &SessionService{w: w, previews: make(chan struct{}, 1)}
}

func (s *SessionService) PickMedia() (string, error) {
	return runtime.OpenFileDialog(s.w.wails, runtime.OpenDialogOptions{
		Title:   "选择交替传译练习素材",
		Filters: []runtime.FileFilter{{DisplayName: "音频和视频", Pattern: mediaPatterns}},
	})
}

func (s *SessionService) CreateSession(path string) (model.Session, error) {
	material, err := NewMaterialService(s.w).ImportMaterial(path, "")
	if err != nil {
		return model.Session{}, err
	}
	return s.CreateSessionFromMaterial(material.ID)
}

func (s *SessionService) CreateSessionFromMaterial(materialID string) (model.Session, error) {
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
	if info, err := os.Stat(material.MediaPath); err != nil || !info.Mode().IsRegular() {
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
		Title: title, MaterialID: material.ID, MediaPath: material.MediaPath, MediaType: material.MediaType, DurationMs: material.DurationMs,
	}, cues)
}

func (s *SessionService) RestartPractice(sessionID string) (model.Session, error) {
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
	var cues sql.NullString
	unavailable := errors.New("原声文件已不在本机，无法重新练习")
	if source.MaterialID != "" {
		// A soft-deleted material still owns its file. Reading it does not restore it.
		err := tx.QueryRowContext(ctx, `SELECT media_path,media_type,duration_ms,cue_points_json FROM materials WHERE id=?`, source.MaterialID).
			Scan(&source.MediaPath, &source.MediaType, &source.DurationMs, &cues)
		if errors.Is(err, sql.ErrNoRows) {
			return model.Session{}, errOriginalMaterialDeleted
		}
		if err != nil {
			return model.Session{}, err
		}
		unavailable = errOriginalMaterialDeleted
	} else if s.w.isManagedSourcePath(source.MediaPath) {
		return model.Session{}, errOriginalMaterialDeleted
	}
	if !filepath.IsAbs(source.MediaPath) {
		return model.Session{}, unavailable
	}
	info, err := os.Stat(source.MediaPath)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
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

func (w *Workspace) isManagedSourcePath(path string) bool {
	library := filepath.Join(w.root, materialDirectory)
	inside := func(dir, candidate string) bool {
		rel, err := filepath.Rel(dir, candidate)
		return err == nil && filepath.IsLocal(rel)
	}
	if inside(library, path) {
		return true
	}
	resolvedLibrary, err := filepath.EvalSymlinks(library)
	if err != nil {
		return false
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	return err == nil && inside(resolvedLibrary, resolvedPath)
}

func createPracticeSession(ctx context.Context, tx *sql.Tx, source model.Session, cues sql.NullString) (model.Session, error) {
	if _, err := decodeCuePoints(cues); err != nil {
		return model.Session{}, err
	}
	id := uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (id,title,media_path,media_type,duration_ms,material_id,cue_points_json)
		VALUES (?,?,?,?,?,?,?)`, id, source.Title, source.MediaPath, source.MediaType, source.DurationMs, source.MaterialID, cues); err != nil {
		return model.Session{}, err
	}
	session, err := db.Session(ctx, tx, id)
	if err != nil {
		return model.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Session{}, err
	}
	return session, nil
}

func (s *SessionService) GetSession(id string) (model.Session, error) {
	session, err := db.Session(s.w.ctx, s.w.db, id)
	return session, missing(err, "练习")
}

func (s *SessionService) SourceURL(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("练习编号无效")
	}
	session, err := s.GetSession(id)
	if err != nil {
		return "", err
	}
	original, err := os.Stat(session.MediaPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("原声文件已不在本机。可以在复盘中回听已保存的译文。")
	}
	if err != nil || !original.Mode().IsRegular() {
		return "", errors.New("无法读取原声文件")
	}
	if cached, err := os.Stat(filepath.Join(s.w.sessionDir(id), previewName(session.MediaType))); err == nil && cached.Size() > 0 && !original.ModTime().After(cached.ModTime()) {
		return s.w.mediaURL("preview", id), nil
	}
	return s.w.mediaURL("source", id), nil
}

func (s *SessionService) ListSessions() ([]model.SessionSummary, error) {
	return db.Sessions(s.w.ctx, s.w.db)
}

func (s *SessionService) FinishSession(id string) (model.Session, error) {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	result, err := s.w.db.ExecContext(s.w.ctx, `UPDATE sessions SET status='completed',updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND EXISTS (SELECT 1 FROM segments WHERE session_id=?)`, id, id)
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
	session, err := s.GetSession(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(s.w.ctx, 15*time.Minute)
	defer cancel()
	return media.Peaks(ctx, session.MediaPath, session.DurationMs, 4000)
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
	session, err := s.GetSession(id)
	if err != nil {
		return "", err
	}
	name := previewName(session.MediaType)
	dir := s.w.sessionDir(id)
	destination := filepath.Join(dir, name)
	if cached, err := os.Stat(destination); err == nil && cached.Size() > 0 {
		if original, err := os.Stat(session.MediaPath); err == nil && !original.ModTime().After(cached.ModTime()) {
			return s.w.mediaURL("preview", id), nil
		}
	}
	// Keep a long transcode out of the session mutation lock.
	file, err := os.CreateTemp(s.w.root, ".preview-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := media.Compatible(ctx, session.MediaPath, session.MediaType, file.Name()); err != nil {
		return "", err
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	if _, err := s.GetSession(id); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := os.Rename(file.Name(), destination); err != nil {
		return "", err
	}
	return s.w.mediaURL("preview", id), nil
}

func previewName(mediaType string) string {
	if mediaType == "video" {
		return "preview.mp4"
	}
	return "preview.mp3"
}
