package service

import (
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
	data, err := os.OpenRoot(s.w.root)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	if err := data.Mkdir(materialDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := data.Lstat(materialDirectory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("本机素材目录不是有效的应用目录")
	}
	return data.OpenRoot(materialDirectory)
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
	size, err := copyMaterial(s.w.ctx, path, files, stagedName)
	if err != nil {
		return model.Material{}, fmt.Errorf("复制素材: %w", err)
	}
	info, err := media.Probe(s.w.ctx, stagedPath)
	if err != nil {
		return model.Material{}, err
	}
	item := model.Material{
		ID: id, Name: filepath.Base(path), MediaPath: filepath.Join(files.Name(), storedName), MediaType: info.Type,
		DurationMs: info.DurationMs, SizeBytes: size, FolderID: folderID, CreatedAt: time.Now().UTC(),
	}
	if err := s.commitMaterialImport(files, stagedName, storedName, item); err != nil {
		return model.Material{}, err
	}
	return item, nil
}

type materialReader struct {
	ctx context.Context
	io.Reader
}

func (r materialReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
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
	size, err := io.Copy(staged, materialReader{ctx: ctx, Reader: original})
	if err == nil {
		err = staged.Sync()
	}
	return size, errors.Join(err, staged.Close())
}

func (s *MaterialService) commitMaterialImport(files *os.Root, stagedName, storedName string, item model.Material) error {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireActiveMaterialFolder(ctx, tx, item.FolderID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO materials (id,name,media_path,media_type,duration_ms,size_bytes,folder_id,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, item.ID, item.Name, item.MediaPath, item.MediaType, item.DurationMs, item.SizeBytes, item.FolderID, item.CreatedAt)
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
		items, err := deleteMaterialRows(ctx, tx, `folder_id=? AND is_deleted=1`, id)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id='',deleted_with_folder=0 WHERE folder_id=?`, id); err != nil {
			return nil, err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM material_folders WHERE id=? AND is_deleted=1`, id)
		return items, changed(result, err, "回收站中的文件夹")
	})
	return err
}

func (s *MaterialService) EmptyTrash() error {
	_, err := s.purgeMaterials(func(ctx context.Context, tx *sql.Tx) ([]purgedMaterial, error) {
		items, err := deleteMaterialRows(ctx, tx, `is_deleted=1`)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id='',deleted_with_folder=0 WHERE folder_id IN
			(SELECT id FROM material_folders WHERE is_deleted=1)`); err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM material_folders WHERE is_deleted=1`)
		return items, err
	})
	return err
}

func (s *MaterialService) AutoCleanExpiredTrash() error {
	return s.autoCleanExpiredTrash(time.Now())
}

func (s *MaterialService) autoCleanExpiredTrash(now time.Time) error {
	cutoff := now.Add(-trashRetention).UTC().Format(time.RFC3339Nano)
	expired := `is_deleted=1 AND ` + materialDeletedDay("deleted_at") + ` <= julianday(?)`
	var removed int64
	committed, err := s.purgeMaterials(func(ctx context.Context, tx *sql.Tx) ([]purgedMaterial, error) {
		items, err := deleteMaterialRows(ctx, tx, expired, cutoff)
		if err != nil {
			return nil, err
		}
		// A material has its own retention period even if its former folder expires first.
		if _, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id='',deleted_with_folder=0 WHERE folder_id IN
			(SELECT id FROM material_folders WHERE `+expired+`)`, cutoff); err != nil {
			return nil, err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM material_folders WHERE `+expired, cutoff)
		if err != nil {
			return nil, err
		}
		folders, err := result.RowsAffected()
		removed = int64(len(items)) + folders
		return items, err
	})
	if committed && removed > 0 {
		s.w.emit("materials:trash-cleaned", removed)
	}
	return err
}

type purgedMaterial struct{ id, path string }

func deleteMaterialRows(ctx context.Context, tx *sql.Tx, condition string, args ...any) ([]purgedMaterial, error) {
	rows, err := tx.QueryContext(ctx, `DELETE FROM materials WHERE `+condition+` RETURNING id,media_path`, args...)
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
	return err == nil, errors.Join(err, s.reconcileMaterialDeletes(finishCtx, files, staged))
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
		name := managedMaterialName(files, item.path)
		if name == "" {
			continue // Legacy external references do not own a file in the library.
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
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM materials WHERE media_path=?)`, item.path).Scan(&stillUsed); err != nil {
			return staged, err
		}
		if stillUsed {
			continue
		}
		pending := materialDelete + item.id
		if err := files.Rename(name, pending); err != nil {
			return staged, fmt.Errorf("无法移除素材文件 %s: %w", name, err)
		}
		staged = append(staged, pending)
	}
	return staged, tx.Commit()
}

func managedMaterialName(files *os.Root, path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	name, err := filepath.Rel(files.Name(), path)
	if err != nil || !filepath.IsLocal(name) || name == "." ||
		strings.HasPrefix(name, materialDelete) || strings.HasPrefix(name, materialImport) {
		return ""
	}
	return name
}

func materialFileInfo(files *os.Root, name string) (os.FileInfo, error) {
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := files.Lstat(parent)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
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
		if id, ok := strings.CutPrefix(name, materialDelete); ok && validID(id) {
			staged = append(staged, name)
		}
	}
	return s.reconcileMaterialDeletes(ctx, files, staged)
}

func (s *MaterialService) reconcileMaterialDeletes(ctx context.Context, files *os.Root, staged []string) error {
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
		if err := reconcileMaterialDelete(ctx, tx, files, pending); err != nil {
			recoveryErr = errors.Join(recoveryErr, fmt.Errorf("清理待删除素材 %s: %w", pending, err))
		}
	}
	return errors.Join(recoveryErr, tx.Commit())
}

func reconcileMaterialDelete(ctx context.Context, tx *sql.Tx, files *os.Root, pending string) error {
	info, err := files.Lstat(pending)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("预留的素材文件不是普通文件")
	}
	id := strings.TrimPrefix(pending, materialDelete)
	var path string
	err = tx.QueryRowContext(ctx, `SELECT media_path FROM materials WHERE id=?`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return files.Remove(pending)
	}
	if err != nil {
		return err
	}
	name := managedMaterialName(files, path)
	if name == "" {
		return errors.New("无法将素材恢复到本机素材目录")
	}
	if _, err := materialFileInfo(files, name); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("素材的恢复位置已被占用")
	}
	return files.Rename(pending, name)
}
