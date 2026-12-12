package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

func (s *ExportService) ExportSimultaneousAudio(sessionID, layout string) (string, error) {
	if !validID(sessionID) || (layout != "stereo" && layout != "split") {
		return "", errors.New("请选择双声道或分轨导出")
	}
	session, err := db.Session(s.w.ctx, s.w.db, sessionID)
	if err != nil {
		return "", missing(err, "练习")
	}
	if session.PracticeMode != model.Simultaneous || session.Status != "completed" || session.MergedAudioPath == "" {
		return "", errors.New("请先完成同传并等待双轨音频就绪")
	}
	var dest string
	if layout == "stereo" {
		dest, err = s.pickDestination(session.Title+"-同传双声道", "mp3", "保存双声道 MP3（左原文、右译文）")
	} else {
		dest, err = runtime.OpenDirectoryDialog(s.w.wails, runtime.OpenDialogOptions{
			Title: "选择保存原文和译文的文件夹", CanCreateDirectories: true,
		})
	}
	if err != nil || dest == "" {
		return "", err
	}
	return s.writeSimultaneousAudio(sessionID, dest, layout)
}

func (s *ExportService) writeSimultaneousAudio(id, dest, layout string) (string, error) {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	session, segments, err := s.material(id)
	if err != nil {
		return "", err
	}
	if session.PracticeMode != model.Simultaneous || session.Status != "completed" {
		return "", errors.New("只能导出已完成的同传练习")
	}
	wave, err := s.w.cachedReviewAudio(session, segments)
	if err != nil {
		return "", fmt.Errorf("无法读取同传音频: %w", err)
	}
	defer wave.file.Close()
	write := func(path, kind string) error {
		track, err := newSimultaneousTrack(wave, segments, kind)
		if err != nil {
			return err
		}
		return media.EncodeTrack(s.w.ctx, path, track)
	}
	if layout == "stereo" {
		if err := s.checkDestination(dest, session, segments); err != nil {
			return "", err
		}
		if err := write(dest, "stereo"); err != nil {
			return "", err
		}
		return dest, nil
	}
	if layout != "split" {
		return "", errors.New("同传导出方式无效")
	}
	// Publish the pair together. Never replace an earlier export or a file
	// that wasn't explicitly chosen in a save dialog.
	base := filepath.Join(dest, exportName(session.Title+"-同传分轨"))
	if err := s.checkDestination(base, session, segments); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(dest, ".ci-tracks-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(stage)
	original := filepath.Join(stage, "原文.mp3")
	translation := filepath.Join(stage, "译文.mp3")
	defer os.Remove(original)
	defer os.Remove(translation)
	if err := write(original, "source"); err != nil {
		return "", err
	}
	if err := write(translation, "target"); err != nil {
		return "", err
	}
	for i := 1; ; i++ {
		out := base
		if i > 1 {
			out = fmt.Sprintf("%s (%d)", base, i)
		}
		if _, err := os.Lstat(out); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if err := os.Rename(stage, out); err != nil {
			return "", err
		}
		return out, nil
	}
}
