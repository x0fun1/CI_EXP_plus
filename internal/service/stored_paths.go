package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ci-trainer/internal/model"
)

func pathWithin(root, path string) (string, bool) {
	if root == "" || !filepath.IsAbs(path) {
		return "", false
	}
	name, err := filepath.Rel(root, path)
	return name, err == nil && filepath.IsLocal(name)
}

func managedMaterialName(storedPath string) string {
	name, err := filepath.Localize(filepath.ToSlash(storedPath))
	if err != nil || name == "." {
		return ""
	}
	if lower := strings.ToLower(name); strings.HasPrefix(lower, materialDelete) || strings.HasPrefix(lower, materialImport) {
		return ""
	}
	return name
}

func (w *Workspace) openLibraryRoot() (*os.Root, error) {
	library := w.paths.LibraryDir()
	info, err := os.Lstat(library)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("本机素材目录不是有效的应用目录")
	}
	return os.OpenRoot(library)
}

func (w *Workspace) materialMediaPath(locator string) (string, error) {
	if filepath.IsAbs(locator) { // Old libraries can reference externally owned files.
		return filepath.Clean(locator), nil
	}
	name := materialLocatorName(locator)
	if name == "" {
		return "", errors.New("素材文件路径无效")
	}
	return w.ResolveMaterialAbsPath(filepath.ToSlash(name))
}

func materialLocatorName(locator string) string {
	if strings.HasPrefix(locator, `\`) || (len(locator) > 1 && locator[1] == ':') {
		return ""
	}
	return managedMaterialName(locator)
}

func (w *Workspace) isManagedSourcePath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	historicalRoots := w.historicalMaterialRoots("")
	for _, root := range historicalRoots {
		if _, ok := pathWithin(root, path); ok && importedMaterialID(path) != "" {
			return true
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if importedMaterialID(resolved) == "" {
		return false
	}
	for _, root := range historicalRoots {
		if canonical, err := filepath.EvalSymlinks(root); err == nil {
			if _, ok := pathWithin(canonical, resolved); ok {
				return true
			}
		}
	}
	return false
}

func importedMaterialID(path string) string {
	name := strings.ToLower(filepath.Base(path))
	ext := filepath.Ext(name)
	id := strings.TrimSuffix(name, ext)
	if ext != "" && validID(id) {
		return id
	}
	return ""
}

func (w *Workspace) sessionMediaPath(session model.Session) (string, error) {
	if session.MaterialID != "" {
		if session.MediaPath == "" {
			return "", errOriginalMaterialDeleted
		}
		return w.materialMediaPath(session.MediaPath)
	}
	if !filepath.IsAbs(session.MediaPath) {
		return "", os.ErrNotExist
	}
	if w.isManagedSourcePath(session.MediaPath) {
		return "", errOriginalMaterialDeleted
	}
	return filepath.Clean(session.MediaPath), nil
}

func (w *Workspace) checkedSessionSource(session model.Session) (string, error) {
	path, err := w.sessionMediaPath(session)
	if err != nil {
		return "", err
	}
	var info os.FileInfo
	if session.MaterialID != "" && !filepath.IsAbs(session.MediaPath) {
		root, openErr := w.openLibraryRoot()
		if openErr != nil {
			return "", openErr
		}
		defer root.Close()
		info, err = materialFileInfo(root, managedMaterialName(session.MediaPath))
	} else {
		info, err = os.Stat(path)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("原声路径不是普通文件")
	}
	return path, nil
}

func (w *Workspace) openSessionSource(session model.Session) (*os.File, error) {
	if session.MaterialID == "" || filepath.IsAbs(session.MediaPath) {
		path, err := w.checkedSessionSource(session)
		if err != nil {
			return nil, err
		}
		return os.Open(path)
	}
	name := managedMaterialName(session.MediaPath)
	if name == "" {
		return nil, os.ErrNotExist
	}
	root, err := w.openLibraryRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := materialFileInfo(root, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("原声路径不是普通文件")
	}
	return root.Open(name)
}

func sessionStoredPath(id, name string) string { return "sessions/" + id + "/" + name }

func recordingStoredPath(sessionID string, sequence int) string {
	return sessionStoredPath(sessionID, fmt.Sprintf("seg_%03d.mp3", sequence))
}

const mergedReviewName = "merged_interleaved.wav"
const mergedMP3Name = "merged_interleaved.mp3"

func (w *Workspace) recordingPath(segment model.Segment) string {
	path := segment.TargetAudioPath
	if filepath.IsAbs(path) { // Legacy, unmanaged recordings can remain outside data/.
		return filepath.Clean(path)
	}
	name, err := filepath.Localize(filepath.ToSlash(path))
	if err != nil || !validID(segment.SessionID) {
		return ""
	}
	absolute := filepath.Join(w.root, name)
	if relative, ok := pathWithin(w.sessionDir(segment.SessionID), absolute); ok && relative != "." {
		return absolute
	}
	return ""
}

func (w *Workspace) resolvedMergedPath(session model.Session) string {
	if !validID(session.ID) {
		return ""
	}
	for _, name := range []string{mergedReviewName, mergedMP3Name} {
		expected := filepath.Join(w.sessionDir(session.ID), name)
		if session.MergedAudioPath == expected || session.MergedAudioPath == sessionStoredPath(session.ID, name) {
			return expected
		}
	}
	return ""
}

func (w *Workspace) withSessionPaths(session model.Session) model.Session {
	session.MediaPath, _ = w.sessionMediaPath(session)
	session.MergedAudioPath = w.resolvedMergedPath(session)
	return session
}

func (w *Workspace) withSegmentPaths(segment model.Segment) model.Segment {
	segment.TargetAudioPath = w.recordingPath(segment)
	return segment
}

func (w *Workspace) historicalMaterialRoots(legacyRoot string) []string {
	roots := []string{w.paths.DefaultLibraryDir, filepath.Join(w.root, materialDirectory)}
	if w.paths.LegacyLibraryDir != "" {
		roots = append(roots, w.paths.LegacyLibraryDir)
	}
	if legacyRoot != "" {
		roots = append(roots, filepath.Join(legacyRoot, materialDirectory))
	}
	return roots
}

func materialRelativeTo(roots []string, oldPath string) string {
	for _, root := range roots {
		if relative, ok := pathWithin(root, oldPath); ok && managedMaterialName(relative) != "" {
			return filepath.ToSlash(relative)
		}
	}
	return ""
}

// Normalize only obsolete absolute snapshots. This runs before any service opens the library.
func (w *Workspace) normalizeStoredPaths(ctx context.Context, legacyRoot string) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	historicalRoots := w.historicalMaterialRoots(legacyRoot)
	if err := w.normalizeMaterialPaths(ctx, tx, historicalRoots); err != nil {
		return err
	}
	dataRoots := []string{w.root, legacyRoot}
	if err := normalizeSessionAudioPaths(ctx, tx, dataRoots); err != nil {
		return err
	}
	return tx.Commit()
}

// It is sufficient to look at the first two characters. Include Windows drive
// and UNC prefixes even when a portable database is opened on another OS.
func absoluteSnapshots(column string) string {
	return `(substr(` + column + `,1,1) IN ('/','\') OR substr(` + column + `,2,1)=':')`
}

func (w *Workspace) normalizeMaterialPaths(ctx context.Context, tx *sql.Tx, historicalRoots []string) error {
	roots := append([]string{w.paths.LibraryDir()}, historicalRoots...)
	paths, err := storedPathRows(ctx, tx, `SELECT id,stored_path FROM materials WHERE `+absoluteSnapshots("stored_path")+` ORDER BY id`)
	if err != nil {
		return err
	}
	for _, item := range paths {
		relative := materialRelativeTo(roots, item.path)
		if relative == "" && filepath.IsAbs(item.path) {
			relative = w.relocatedMaterialName(item.id, item.path)
		}
		external := ""
		if relative == "" {
			external = item.path
		}
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET stored_path=?,legacy_external_path=? WHERE id=?`, relative, external, item.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET material_id=?,media_path='' WHERE material_id='' AND media_path=?`, item.id, item.path); err != nil {
			return err
		}
	}
	// A dangling identity must never let a history item open a stale physical copy.
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET media_path='' WHERE material_id<>'' AND media_path<>''`); err != nil {
		return err
	}
	paths, err = storedPathRows(ctx, tx, `SELECT id,media_path FROM sessions WHERE material_id='' AND `+absoluteSnapshots("media_path"))
	if err != nil {
		return err
	}
	for _, item := range paths {
		relative := materialRelativeTo(roots, item.path)
		if relative == "" {
			continue
		}
		var materialID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM materials WHERE stored_path=? ORDER BY id LIMIT 1`, relative).Scan(&materialID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if materialID == "" && materialRelativeTo(historicalRoots, item.path) != "" {
			// Only old app-generated copies are stale managed references. A
			// standalone practice can legitimately reference a nearby file.
			materialID = importedMaterialID(item.path)
		}
		if materialID != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET media_path='',material_id=? WHERE id=?`, materialID, item.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *Workspace) relocatedMaterialName(id, previous string) string {
	name := filepath.Base(previous)
	if managedMaterialName(name) == "" {
		return ""
	}
	// Old imports are named <material UUID>.<ext>, even if their former app root has moved.
	if generated := importedMaterialID(previous); generated != "" && generated == id {
		return name
	}
	// A custom legacy name must point to a real file in the active library if its
	// original location is not known. Leave live external references alone.
	if _, err := os.Stat(previous); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	root, err := w.openLibraryRoot()
	if err != nil {
		return ""
	}
	defer root.Close()
	for parent := filepath.Dir(previous); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		base := filepath.Base(parent)
		if !strings.EqualFold(base, materialDirectory) && !strings.EqualFold(base, "library") {
			continue
		}
		if relative := materialRelativeTo([]string{parent}, previous); relative != "" {
			if info, err := materialFileInfo(root, filepath.FromSlash(relative)); err == nil && info.Mode().IsRegular() {
				return relative
			}
		}
	}
	return ""
}

type storedPathRow struct{ id, path string }

func storedPathRows(ctx context.Context, tx *sql.Tx, query string) ([]storedPathRow, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []storedPathRow
	for rows.Next() {
		var item storedPathRow
		if err := rows.Scan(&item.id, &item.path); err != nil {
			return nil, err
		}
		paths = append(paths, item)
	}
	return paths, rows.Err()
}

func normalizeSessionAudioPaths(ctx context.Context, tx *sql.Tx, dataRoots []string) error {
	paths, err := storedPathRows(ctx, tx, `SELECT id,merged_audio_path FROM sessions WHERE `+absoluteSnapshots("merged_audio_path"))
	if err != nil {
		return err
	}
	for _, item := range paths {
		name := mergedReviewName
		if filepath.Ext(item.path) == ".mp3" {
			name = mergedMP3Name
		}
		if validID(item.id) && isLegacySessionFile(item.path, item.id, name) {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET merged_audio_path=? WHERE id=?`, sessionStoredPath(item.id, name), item.id); err != nil {
				return err
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,session_id,seq_index,target_audio_path FROM segments WHERE `+absoluteSnapshots("target_audio_path"))
	if err != nil {
		return err
	}
	defer rows.Close()
	var recordings []storedPathRow
	for rows.Next() {
		var item storedPathRow
		var id string
		var sequence int
		if err := rows.Scan(&item.id, &id, &sequence, &item.path); err != nil {
			return err
		}
		if !validID(id) {
			continue
		}
		canonical := recordingStoredPath(id, sequence)
		if strings.EqualFold(filepath.Ext(item.path), ".wav") {
			canonical = sessionStoredPath(id, fmt.Sprintf("seg_%03d.wav", sequence))
		}
		for _, root := range dataRoots {
			if root != "" {
				if relative, ok := pathWithin(filepath.Join(root, "sessions", id), item.path); ok && relative != "." {
					recordings = append(recordings, storedPathRow{item.id, sessionStoredPath(id, filepath.ToSlash(relative))})
					canonical = ""
					break
				}
			}
		}
		if canonical != "" && isLegacySessionFile(item.path, id, filepath.Base(canonical)) {
			recordings = append(recordings, storedPathRow{item.id, canonical})
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, item := range recordings {
		if _, err := tx.ExecContext(ctx, `UPDATE segments SET target_audio_path=? WHERE id=?`, item.path, item.id); err != nil {
			return err
		}
	}
	return nil
}

func isLegacySessionFile(path, id, name string) bool {
	path = strings.ReplaceAll(path, `\`, "/")
	return strings.HasSuffix(path, "/"+sessionStoredPath(id, name))
}

// A whole-directory move must not orphan absolute legacy references or assume
// ownership of files that users linked from outside the managed library.
func (w *Workspace) checkUnmanagedLibraryReferences(ctx context.Context, roots ...string) error {
	rows, err := w.db.QueryContext(ctx, `SELECT legacy_external_path FROM materials WHERE legacy_external_path<>''
		UNION SELECT media_path FROM sessions WHERE material_id='' AND media_path<>''
		UNION SELECT target_audio_path FROM segments WHERE `+absoluteSnapshots("target_audio_path"))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		if !filepath.IsAbs(path) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		for _, root := range roots {
			_, direct := pathWithin(root, path)
			_, throughLink := pathWithin(root, resolved)
			if direct || throughLink {
				return fmt.Errorf("此目录包含旧练习引用的外部文件 %q。请选择不包含这些文件的素材库位置", path)
			}
		}
	}
	return rows.Err()
}
