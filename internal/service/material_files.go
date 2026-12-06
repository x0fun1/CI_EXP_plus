package service

import (
	"ci-trainer/internal/fileio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

const (
	materialDirectory = "materials"
	materialImport    = ".import-"
	materialDelete    = ".pending-delete-"
	trashRetention    = 7 * 24 * time.Hour
)

func (s *MaterialService) openMaterialRoot() (*os.Root, error) {
	return s.w.openLibraryRoot()
}

func (s *MaterialService) ImportMaterial(path, folderID string) (model.Material, error) {
	if err := checkMaterialFolderID(folderID); err != nil {
		return model.Material{}, err
	}
	if !filepath.IsAbs(path) {
		return model.Material{}, errors.New("请选择本地音视频文件")
	}
	path = filepath.Clean(path)
	extension := strings.ToLower(filepath.Ext(path))
	if extension == "" || !strings.Contains(";"+mediaPatterns+";", ";*"+extension+";") {
		return model.Material{}, errors.New("不支持该文件格式。请选择 MP3、WAV、M4A、FLAC、MP4、MKV 或 WebM 等音视频文件")
	}
	// The stage, probe, rename and database commit must use the same library.
	s.w.files.Lock()
	defer s.w.files.Unlock()
	if err := requireActiveMaterialFolder(s.w.ctx, s.w.db, folderID); err != nil {
		return model.Material{}, err
	}

	files, err := s.openMaterialRoot()
	if err != nil {
		return model.Material{}, fmt.Errorf("打开素材目录: %w", err)
	}
	defer files.Close()
	id := uuid.NewString()
	storedName := id + extension
	stagedName := materialImport + storedName
	stagedPath := filepath.Join(files.Name(), stagedName)
	defer files.Remove(stagedName)
	committed := false
	defer func() {
		if !committed {
			s.w.libraryUsage.invalidate()
		}
	}()
	size, err := copyMaterial(s.w.ctx, path, files, stagedName)
	if err != nil {
		return model.Material{}, fmt.Errorf("复制素材: %w", err)
	}
	info, err := media.Probe(s.w.ctx, stagedPath)
	if err != nil {
		return model.Material{}, err
	}
	storedPath, err := s.w.ResolveMaterialAbsPath(storedName)
	if err != nil {
		return model.Material{}, err
	}
	item := model.Material{
		ID: id, Name: filepath.Base(path), MediaPath: storedPath, MediaType: info.Type,
		DurationMs: info.DurationMs, SizeBytes: size, FolderID: folderID, CreatedAt: time.Now().UTC(),
	}
	if err := s.commitMaterialImport(files, stagedName, storedName, item); err != nil {
		return model.Material{}, err
	}
	committed = true
	s.w.libraryUsage.adjust(s.w.paths.LibraryDir(), size)
	return item, nil
}

func copyMaterial(ctx context.Context, path string, files *os.Root, stagedName string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, errors.New("无法读取本地媒体文件")
	}
	original, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer original.Close()
	staged, err := files.OpenFile(stagedName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	size, err := io.Copy(staged, fileio.Reader{Context: ctx, Source: original})
	if err == nil {
		err = staged.Sync()
	}
	return size, errors.Join(err, staged.Close())
}

func (s *MaterialService) commitMaterialImport(files *os.Root, stagedName, storedName string, item model.Material) error {
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireActiveMaterialFolder(ctx, tx, item.FolderID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO materials (id,name,stored_path,media_type,duration_ms,size_bytes,folder_id,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, item.ID, item.Name, storedName, item.MediaType, item.DurationMs, item.SizeBytes, item.FolderID, item.CreatedAt)
	if err != nil {
		return err
	}
	if err := files.Rename(stagedName, storedName); err != nil {
		return fmt.Errorf("保存素材文件: %w", err)
	}
	err = tx.Commit()
	if err == nil {
		return nil
	}
	// A failed commit can have an uncertain outcome. Check persisted state before removing the copy.
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var id string
	checkErr := s.w.db.QueryRowContext(checkCtx, `SELECT id FROM materials WHERE id=?`, item.ID).Scan(&id)
	switch {
	case checkErr == nil:
		return nil
	case errors.Is(checkErr, sql.ErrNoRows):
		return errors.Join(err, files.Remove(storedName))
	default:
		return errors.Join(err, checkErr)
	}
}

func (s *MaterialService) PermanentDeleteMaterial(id string) error {
	if !validID(id) {
		return errors.New("素材编号无效")
	}
	_, err := s.purgeMaterials(func(ctx context.Context, tx *sql.Tx) ([]purgedMaterial, error) {
		items, err := deleteMaterialRows(ctx, tx, `id=? AND is_deleted=1`, id)
		if err == nil && len(items) == 0 {
			err = errors.New("找不到回收站中的素材")
		}
		return items, err
	})
	return err
}

func (s *MaterialService) PermanentDeleteFolder(id string) error {
	if !validID(id) {
		return errors.New("文件夹编号无效")
	}
	_, err := s.purgeMaterials(func(ctx context.Context, tx *sql.Tx) ([]purgedMaterial, error) {
		const folderIDs = `WITH RECURSIVE folder_tree(id) AS (
			SELECT id FROM material_folders WHERE id=?
			UNION SELECT f.id FROM material_folders f JOIN folder_tree t ON f.parent_id=t.id
		) SELECT id FROM folder_tree`
		var rootDeleted int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM material_folders WHERE id=? AND is_deleted=1`, id).Scan(&rootDeleted); err != nil {
			return nil, err
		}
		if rootDeleted == 0 {
			return nil, errors.New("找不到回收站中的文件夹")
		}
		items, err := deleteMaterialRows(ctx, tx, `folder_id IN (`+folderIDs+`) AND is_deleted=1`, id)
		if err != nil {
			return nil, err
		}
		// Keep active records reachable if older data or a partial restore left
		// them below a folder in the trash.
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id='',deleted_with_folder=0
			WHERE folder_id IN (`+folderIDs+`) AND is_deleted=0`, id); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE material_folders SET parent_id=''
			WHERE parent_id IN (`+folderIDs+`) AND is_deleted=0`, id); err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM material_folders WHERE id IN (`+folderIDs+`) AND is_deleted=1`, id)
		return items, err
	})
	return err
}

func (s *MaterialService) EmptyTrash() error {
	_, err := s.purgeMaterials(func(ctx context.Context, tx *sql.Tx) ([]purgedMaterial, error) {
		items, err := deleteMaterialRows(ctx, tx, `is_deleted=1`)
		if err != nil {
			return nil, err
		}
		const folderIDs = `WITH RECURSIVE folder_tree(id) AS (
			SELECT id FROM material_folders WHERE is_deleted=1
			UNION SELECT f.id FROM material_folders f JOIN folder_tree t ON f.parent_id=t.id
		) SELECT id FROM folder_tree`
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id='',deleted_with_folder=0 WHERE folder_id IN (`+folderIDs+`) AND is_deleted=0`); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE material_folders SET parent_id='' WHERE parent_id IN (`+folderIDs+`) AND is_deleted=0`); err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM material_folders WHERE id IN (`+folderIDs+`) AND is_deleted=1`)
		return items, err
	})
	return err
}

func (s *MaterialService) AutoCleanExpiredTrash() error {
	return s.autoCleanExpiredTrash(time.Now())
}

func (s *MaterialService) autoCleanExpiredTrash(now time.Time) error {
	cutoff := now.Add(-trashRetention)
	var removed int64
	committed, err := s.purgeMaterials(func(ctx context.Context, tx *sql.Tx) ([]purgedMaterial, error) {
		var items []purgedMaterial
		if err := forExpiredTrash(ctx, tx, "materials", cutoff, func(where string, ids []any) error {
			batch, err := deleteMaterialRows(ctx, tx, where, ids...)
			items = append(items, batch...)
			return err
		}); err != nil {
			return nil, err
		}
		removed = int64(len(items))
		err := forExpiredTrash(ctx, tx, "material_folders", cutoff, func(where string, ids []any) error {
			// A material has its own retention period even if its former folder expires first.
			if _, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id='',deleted_with_folder=0 WHERE folder_id IN
				(SELECT id FROM material_folders WHERE `+where+`)`, ids...); err != nil {
				return err
			}
			// Preserve surviving child folders by detaching them before an expired
			// parent is removed. Children in this batch are deleted below as usual.
			if _, err := tx.ExecContext(ctx, `UPDATE material_folders SET parent_id=''
				WHERE parent_id IN (SELECT id FROM material_folders WHERE `+where+`)`, ids...); err != nil {
				return err
			}
			result, err := tx.ExecContext(ctx, `DELETE FROM material_folders WHERE `+where, ids...)
			if err != nil {
				return err
			}
			folders, err := result.RowsAffected()
			removed += folders
			return err
		})
		return items, err
	})
	if committed && removed > 0 {
		s.w.emit("materials:trash-cleaned", removed)
	}
	return err
}

func forExpiredTrash(ctx context.Context, tx *sql.Tx, table string, cutoff time.Time, apply func(string, []any) error) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,deleted_at FROM `+table+` WHERE is_deleted=1 AND deleted_at IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []any
	for rows.Next() {
		var id string
		var stamp any
		if err := rows.Scan(&id, &stamp); err != nil {
			return err
		}
		// The DATETIME driver decodes current and legacy timestamps without
		// SQLite's millisecond date rounding. Unknown values remain recoverable.
		if at, ok := stamp.(time.Time); ok && !at.After(cutoff) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for len(ids) > 0 {
		n := min(len(ids), 256)
		if err := apply(`id IN (`+strings.Repeat("?,", n-1)+`?)`, ids[:n]); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}

type purgedMaterial struct{ id, path string }

func deleteMaterialRows(ctx context.Context, tx *sql.Tx, condition string, args ...any) ([]purgedMaterial, error) {
	rows, err := tx.QueryContext(ctx, `DELETE FROM materials WHERE `+condition+` RETURNING id,stored_path`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []purgedMaterial
	for rows.Next() {
		var item purgedMaterial
		if err := rows.Scan(&item.id, &item.path); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// purgeMaterials reports whether the database change committed separately from
// cleanup errors, since a staged file may require another attempt to unlink.
func (s *MaterialService) purgeMaterials(removeRows func(context.Context, *sql.Tx) ([]purgedMaterial, error)) (bool, error) {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	s.w.libraryRead.Lock()
	defer s.w.libraryRead.Unlock()
	files, err := s.openMaterialRoot()
	if err != nil {
		return false, err
	}
	defer files.Close()
	ctx := s.w.ctx
	if err := s.recoverMaterialDeletes(ctx, files); err != nil {
		return false, err
	}
	staged, err := s.stageMaterialDeletes(ctx, files, removeRows)
	// Reconcile even if a rename or the transaction failed midway through a batch.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	return err == nil, errors.Join(err, s.reconcileMaterialDeletes(finishCtx, files, staged, true))
}

func (s *MaterialService) stageMaterialDeletes(ctx context.Context, files *os.Root, removeRows func(context.Context, *sql.Tx) ([]purgedMaterial, error)) ([]string, error) {
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	items, err := removeRows(ctx, tx)
	if err != nil {
		return nil, err
	}
	var staged []string
	for _, item := range items {
		if item.path == "" {
			continue // Legacy external references do not own a file in the library.
		}
		name := managedMaterialName(item.path)
		if name == "" {
			return staged, errors.New("待删除的素材路径无效")
		}
		info, err := materialFileInfo(files, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return staged, fmt.Errorf("无法读取待删除的素材文件: %w", err)
		}
		if !info.Mode().IsRegular() || !validID(item.id) {
			return staged, fmt.Errorf("待删除的素材文件无效: %s", name)
		}
		var stillUsed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM materials WHERE stored_path=?)`, item.path).Scan(&stillUsed); err != nil {
			return staged, err
		}
		if stillUsed {
			continue
		}
		pending := materialDelete + item.id + "-" + uuid.NewString()
		if _, err := files.Lstat(pending); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				err = os.ErrExist
			}
			return staged, fmt.Errorf("待删除素材的暂存路径: %w", err)
		}
		if err := files.Rename(name, pending); err != nil {
			return staged, fmt.Errorf("无法移除素材文件 %s: %w", name, err)
		}
		staged = append(staged, pending)
	}
	return staged, tx.Commit()
}

func materialFileInfo(files *os.Root, name string) (os.FileInfo, error) {
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := files.Lstat(parent)
		if err != nil {
			return nil, err
		}
		if info.Mode().Type() != os.ModeDir {
			return nil, errors.New("素材路径包含无效的子目录")
		}
	}
	return files.Lstat(name)
}

func (s *MaterialService) recoverMaterialDeletes(ctx context.Context, files *os.Root) error {
	dir, err := files.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.Readdirnames(-1)
	if err := errors.Join(err, dir.Close()); err != nil {
		return err
	}
	var staged []string
	for _, name := range entries {
		if pendingMaterialID(name) != "" {
			staged = append(staged, name)
		}
	}
	return s.reconcileMaterialDeletes(ctx, files, staged, false)
}

func pendingMaterialID(name string) string {
	parts, ok := strings.CutPrefix(name, materialDelete)
	if !ok {
		return ""
	}
	const uuidLen = 36
	if validID(parts) {
		return parts // Stage names used by earlier releases.
	}
	if len(parts) == 2*uuidLen+1 && parts[uuidLen] == '-' && validID(parts[:uuidLen]) && validID(parts[uuidLen+1:]) {
		return parts[:uuidLen]
	}
	return ""
}

func (s *MaterialService) reconcileMaterialDeletes(ctx context.Context, files *os.Root, staged []string, owned bool) error {
	if len(staged) == 0 {
		return nil
	}
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var recoveryErr error
	for _, pending := range staged {
		if err := s.reconcileMaterialDelete(ctx, tx, files, pending, owned); err != nil {
			recoveryErr = errors.Join(recoveryErr, fmt.Errorf("清理待删除素材 %s: %w", pending, err))
		}
	}
	return errors.Join(recoveryErr, tx.Commit())
}

func (s *MaterialService) reconcileMaterialDelete(ctx context.Context, tx *sql.Tx, files *os.Root, pending string, owned bool) error {
	var path string
	var size int64
	err := tx.QueryRowContext(ctx, `SELECT stored_path,size_bytes FROM materials WHERE id=?`, pendingMaterialID(pending)).Scan(&path, &size)
	missingRow := errors.Is(err, sql.ErrNoRows)
	if missingRow && !owned {
		// A name alone does not prove an untracked file was ever staged by us.
		return nil
	}
	if err != nil && !missingRow {
		return err
	}
	info, err := files.Lstat(pending)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		if !owned {
			return nil
		}
		return errors.New("预留的素材文件不是普通文件")
	}
	if missingRow {
		if err := files.Remove(pending); err != nil {
			return err
		}
		s.w.libraryUsage.adjust(s.w.paths.LibraryDir(), -info.Size())
		return nil
	}
	name := managedMaterialName(path)
	if name == "" {
		if !owned {
			return nil
		}
		return errors.New("无法将素材恢复到本机素材目录")
	}
	if !owned && (size <= 0 || size != info.Size()) {
		return nil
	}
	if _, err := materialFileInfo(files, name); !errors.Is(err, os.ErrNotExist) {
		if !owned && err == nil {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.New("素材的恢复位置已被占用")
	}
	return files.Rename(pending, name)
}
