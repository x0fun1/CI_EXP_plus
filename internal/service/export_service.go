package service

import (
	"ci-trainer/internal/db"
	"ci-trainer/internal/fileio"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ExportService struct{ w *Workspace }

func NewExportService(w *Workspace) *ExportService { return &ExportService{w: w} }

func (s *ExportService) ExportAudio(sessionID, format string) (string, error) {
	if format != "mp3" && format != "wav" {
		return "", errors.New("音频导出格式必须为 MP3 或 WAV")
	}
	session, _, err := s.material(sessionID)
	if err != nil {
		return "", err
	}
	dest, err := s.pickDestination(session.Title+"-译文", format, "导出完整译文音频")
	if err != nil || dest == "" {
		return "", err
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	session, segments, err := s.material(sessionID)
	if err != nil {
		return "", err
	}
	if err := s.checkDestination(dest, session, segments); err != nil {
		return "", err
	}
	if err := s.writeAudio(dest, format, segments); err != nil {
		return "", err
	}
	return dest, nil
}

func (s *ExportService) ExportMergedAudio(sessionID string) (string, error) {
	session, segments, err := s.material(sessionID)
	if err != nil {
		return "", err
	}
	if session.PracticeMode == model.Simultaneous {
		return "", errors.New("请使用同传双声道或分轨导出")
	}
	if session.MergedAudioPath == "" {
		return "", errors.New("此练习尚未生成原译融合音频")
	}
	dest, err := s.pickDestination(session.Title+"-原译融合", "wav", "导出原译融合音频")
	if err != nil || dest == "" {
		return "", err
	}
	if err := s.writeMergedAudio(dest, session, segments); err != nil {
		return "", err
	}
	return dest, nil
}

func (s *ExportService) writeMergedAudio(dest string, session model.Session, segments []model.Segment) error {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	if err := s.checkDestination(dest, session, segments); err != nil {
		return err
	}
	wave, err := s.w.cachedReviewAudio(session, segments)
	if err != nil {
		return fmt.Errorf("无法读取已生成的融合音频: %w", err)
	}
	defer wave.file.Close()
	output, err := os.CreateTemp(filepath.Dir(dest), ".ci-audio-*")
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	_, copyErr := io.Copy(output, fileio.Reader{Context: s.w.ctx, Source: wave.file})
	if copyErr == nil {
		copyErr = output.Sync()
	}
	if err := errors.Join(copyErr, output.Close()); err != nil {
		return fmt.Errorf("保存原译融合音频: %w", err)
	}
	if err := s.w.ctx.Err(); err != nil {
		return err
	}
	return os.Rename(output.Name(), dest)
}

func (s *ExportService) ExportMarkdown(sessionID string) (string, error) {
	session, _, err := s.material(sessionID)
	if err != nil {
		return "", err
	}
	dest, err := s.pickDestination(session.Title+"-复盘", "md", "导出 Markdown 复盘报告")
	if err != nil || dest == "" {
		return "", err
	}
	s.w.files.Lock()
	defer s.w.files.Unlock()
	session, segments, err := s.material(sessionID)
	if err != nil {
		return "", err
	}
	if err := s.checkDestination(dest, session, segments); err != nil {
		return "", err
	}
	if err := fileio.WriteAtomic(dest, []byte(markdownReport(session, segments))); err != nil {
		return "", fmt.Errorf("保存 Markdown: %w", err)
	}
	return dest, nil
}

func (s *ExportService) material(id string) (model.Session, []model.Segment, error) {
	session, err := db.Session(s.w.ctx, s.w.db, id)
	if err != nil {
		return session, nil, missing(err, "练习")
	}
	segments, err := db.Segments(s.w.ctx, s.w.db, id)
	if err == nil && len(segments) == 0 {
		err = errors.New("此练习没有可导出的片段")
	}
	for i := range segments {
		segments[i] = s.w.withSegmentPaths(segments[i])
	}
	return s.w.withSessionPaths(session), segments, err
}

func exportName(title string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, title))
}

func (s *ExportService) pickDestination(title, ext, dialogTitle string) (string, error) {
	name := exportName(title)
	path, err := runtime.SaveFileDialog(s.w.wails, runtime.SaveDialogOptions{
		Title: dialogTitle, DefaultFilename: name + "." + ext, CanCreateDirectories: true,
		Filters: []runtime.FileFilter{{DisplayName: strings.ToUpper(ext), Pattern: "*." + ext}},
	})
	if err == nil && path != "" && !strings.EqualFold(filepath.Ext(path), "."+ext) {
		path += "." + ext
	}
	return path, err
}

func (s *ExportService) checkDestination(dest string, session model.Session, segments []model.Segment) error {
	// Resolve directory symlinks so an export cannot overwrite an application file
	// or one of the media files that the report references.
	dir, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil {
		return err
	}
	for _, protected := range []string{s.w.root, s.w.paths.LibraryDir()} {
		root, err := filepath.EvalSymlinks(protected)
		if err != nil {
			return err
		}
		if _, inside := pathWithin(root, dir); inside {
			return errors.New("请选择应用数据和素材库目录之外的导出位置")
		}
	}
	final := filepath.Join(dir, filepath.Base(dest))
	if _, err := os.Lstat(final); err == nil {
		target, err := os.Stat(final)
		if err != nil {
			return err
		}
		paths := []string{session.MediaPath, session.MergedAudioPath}
		for _, segment := range segments {
			paths = append(paths, segment.TargetAudioPath)
		}
		for _, path := range paths {
			if original, err := os.Stat(path); err == nil && os.SameFile(original, target) {
				return errors.New("导出路径与练习素材或录音相同，请另选位置")
			}
		}
	}
	return nil
}

func (s *ExportService) writeAudio(dest, format string, segments []model.Segment) error {
	var manifest strings.Builder
	manifest.WriteString("ffconcat version 1.0\n")
	for _, segment := range segments {
		absolute := s.w.recordingPath(segment)
		path := filepath.ToSlash(absolute)
		if absolute == "" || strings.ContainsAny(path, "\r\n") {
			return fmt.Errorf("片段 %d 的录音路径无效", segment.SeqIndex)
		}
		if stat, err := os.Stat(absolute); err != nil || !stat.Mode().IsRegular() {
			return fmt.Errorf("找不到片段 %d 的录音文件", segment.SeqIndex)
		}
		fmt.Fprintf(&manifest, "file '%s'\n", strings.ReplaceAll("file:"+path, "'", "'\\''"))
	}
	list, err := os.CreateTemp(s.w.root, "concat-*.ffconcat")
	if err != nil {
		return err
	}
	defer os.Remove(list.Name())
	_, writeErr := list.WriteString(manifest.String())
	if err := errors.Join(writeErr, list.Close()); err != nil {
		return err
	}
	output, err := os.CreateTemp(filepath.Dir(dest), ".ci-audio-*")
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	if err := output.Close(); err != nil {
		return err
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-f", "concat", "-safe", "0", "-protocol_whitelist", "file",
		"-i", list.Name(), "-map", "0:a:0", "-ar", "16000", "-ac", "1"}
	if format == "mp3" {
		args = append(args, "-c:a", "libmp3lame", "-q:a", "3")
	} else {
		args = append(args, "-c:a", "pcm_s16le")
	}
	ctx, cancel := context.WithTimeout(s.w.ctx, 15*time.Minute)
	defer cancel()
	if _, err := media.Run(ctx, "ffmpeg", append(args, "-f", format, output.Name())...); err != nil {
		return err
	}
	return os.Rename(output.Name(), dest)
}

func markdownReport(session model.Session, segments []model.Segment) string {
	var out strings.Builder
	mode := "交传"
	if session.PracticeMode == model.Simultaneous {
		mode = "同传"
	}
	fmt.Fprintf(&out, "# %s · %s复盘\n\n", markdownLine(session.Title), mode)
	name := session.Title
	if session.MediaPath != "" {
		name = filepath.Base(session.MediaPath)
	}
	fmt.Fprintf(&out, "- 素材：%s\n- 原声时长：%s\n- 练习日期：%s\n- 分段数：%d\n\n",
		markdownLine(name), timestamp(session.DurationMs), session.CreatedAt.Local().Format("2006-01-02 15:04"), len(segments))
	for _, segment := range segments {
		fmt.Fprintf(&out, "## 片段 %02d\n\n### 原文（%s – %s）\n\n", segment.SeqIndex, timestamp(segment.SourceStartMs), timestamp(segment.SourceEndMs))
		writeTranscript(&out, segment.SourceText, segment.ASRStatus)
		fmt.Fprintf(&out, "### 译文（%s）\n\n", timestamp(segment.TargetDurationMs))
		writeTranscript(&out, segment.TargetText, segment.ASRStatus)
		if segment.AIFeedbackJSON == "" {
			continue
		}
		var feedback model.AIFeedback
		if err := json.Unmarshal([]byte(segment.AIFeedbackJSON), &feedback); err != nil {
			out.WriteString("### AI 诊断\n\n诊断数据无法解析。\n\n")
			continue
		}
		fmt.Fprintf(&out, "### AI 诊断 · %d/100\n\n", feedback.Score)
		for _, group := range []struct {
			label string
			items []model.FeedbackIssue
		}{{"漏译", feedback.Omissions}, {"错译与偏差", feedback.Mistranslations}} {
			fmt.Fprintf(&out, "#### %s（%d）\n\n", group.label, len(group.items))
			for _, item := range group.items {
				fmt.Fprintf(&out, "- %s\n", markdownLine(item.Explanation))
				if item.SourceSnippet != "" {
					fmt.Fprintf(&out, "  - 原文：%s\n", markdownLine(item.SourceSnippet))
				}
				if item.TargetSnippet != "" {
					fmt.Fprintf(&out, "  - 译文：%s\n", markdownLine(item.TargetSnippet))
				}
			}
			out.WriteByte('\n')
		}
		if len(feedback.DeliverySuggestions) > 0 {
			out.WriteString("#### 表达与流畅度\n\n")
			for _, suggestion := range feedback.DeliverySuggestions {
				fmt.Fprintf(&out, "- %s\n", markdownLine(suggestion))
			}
			out.WriteByte('\n')
		}
		out.WriteString("#### 参考译文\n\n")
		writeTranscript(&out, feedback.ReferenceTranslation, "done")
	}
	return out.String()
}

func timestamp(ms int64) string {
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func writeTranscript(out *strings.Builder, text, status string) {
	if strings.TrimSpace(text) == "" {
		switch status {
		case "failed":
			text = "识别失败。"
		case "done":
			text = "未识别到语音。"
		default:
			text = "等待识别。"
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		fmt.Fprintf(out, "> %s\n", markdownLine(line))
	}
	out.WriteByte('\n')
}

var markdownEscapes = strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]",
	"<", "&lt;", ">", "&gt;", "&", "&amp;", "|", "\\|", "#", "\\#", "\r", " ", "\n", " ")

func markdownLine(text string) string { return markdownEscapes.Replace(text) }
