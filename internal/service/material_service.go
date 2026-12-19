package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ci-trainer/internal/db"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type MaterialService struct{ w *Workspace }

func NewMaterialService(w *Workspace) *MaterialService { return &MaterialService{w: w} }

const materialSelect = `SELECT m.id,m.name,COALESCE(NULLIF(m.stored_path,''),m.legacy_external_path),m.media_type,m.duration_ms,m.size_bytes,
	COALESCE(m.folder_id,''),COALESCE(m.is_deleted,0),m.deleted_at,m.created_at FROM materials m`

const activeMaterialPage = ` WHERE COALESCE(m.folder_id,'')=? AND COALESCE(m.is_deleted,0)=0`

const folderSelect = `SELECT f.id,f.name,COALESCE(f.is_deleted,0),f.deleted_at,f.created_at,
	COUNT(m.id),COALESCE(SUM(m.size_bytes),0),COALESCE(f.parent_id,'') FROM material_folders f LEFT JOIN materials m
	ON m.folder_id=f.id AND COALESCE(m.is_deleted,0)=COALESCE(f.is_deleted,0)`

const folderSubtreeCTE = `WITH RECURSIVE folder_tree(id) AS (
	SELECT id FROM material_folders WHERE id=?
	UNION SELECT f.id FROM material_folders f JOIN folder_tree t ON f.parent_id=t.id
)`

// The SQLite driver writes Go's UTC time representation by default. SQLite's
// date functions accept the same timestamp once its zone suffix is ISO 8601.
func materialDeletedDay(column string) string {
	return `julianday(REPLACE(` + column + `, ' +0000 UTC', 'Z'))`
}

func scanMaterial(row db.Scanner) (model.Material, error) {
	var m model.Material
	var created *time.Time
	err := row.Scan(&m.ID, &m.Name, &m.MediaPath, &m.MediaType, &m.DurationMs, &m.SizeBytes, &m.FolderID, &m.IsDeleted, &m.DeletedAt, &created)
	if created != nil {
		m.CreatedAt = *created
	}
	return m, err
}

func scanMaterialFolder(row db.Scanner) (model.MaterialFolder, error) {
	var f model.MaterialFolder
	var created *time.Time
	err := row.Scan(&f.ID, &f.Name, &f.IsDeleted, &f.DeletedAt, &created, &f.MaterialCount, &f.SizeBytes, &f.ParentID)
	if created != nil {
		f.CreatedAt = *created
	}
	return f, err
}

func materialRows(ctx context.Context, q db.Reader, suffix string, args ...any) ([]model.Material, error) {
	rows, err := q.QueryContext(ctx, materialSelect+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Material{}
	for rows.Next() {
		material, err := scanMaterial(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, material)
	}
	return out, rows.Err()
}

func materialFolderRows(ctx context.Context, q db.Reader, filterAndOrder string, args ...any) ([]model.MaterialFolder, error) {
	rows, err := q.QueryContext(ctx, folderSelect+filterAndOrder, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.MaterialFolder{}
	for rows.Next() {
		folder, err := scanMaterialFolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, folder)
	}
	return out, rows.Err()
}

func materialForPractice(ctx context.Context, q db.Reader, id string) (model.Material, error) {
	if !validID(id) {
		return model.Material{}, errors.New("素材编号无效")
	}
	item, err := scanMaterial(q.QueryRowContext(ctx, materialSelect+` WHERE m.id=? AND COALESCE(m.is_deleted,0)=0
		AND (COALESCE(m.folder_id,'')='' OR EXISTS (SELECT 1 FROM material_folders f WHERE f.id=m.folder_id AND COALESCE(f.is_deleted,0)=0))`, id))
	return item, missing(err, "可用素材")
}

func checkMaterialFolderID(id string) error {
	if id != "" && !validID(id) {
		return errors.New("文件夹编号无效")
	}
	return nil
}

func requireActiveMaterialFolder(ctx context.Context, q db.Reader, id string) error {
	if id == "" {
		return nil
	}
	var exists int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM material_folders WHERE id=? AND COALESCE(is_deleted,0)=0`, id).Scan(&exists)
	return missing(err, "可用文件夹")
}

func (s *MaterialService) mutate(fn func(context.Context, *sql.Tx) error) error {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *MaterialService) PickMediaFiles() ([]string, error) {
	return runtime.OpenMultipleFilesDialog(s.w.wails, runtime.OpenDialogOptions{
		Title:   "导入音频或视频素材",
		Filters: []runtime.FileFilter{{DisplayName: "音频和视频", Pattern: mediaPatterns}},
	})
}

func (s *MaterialService) CreateFolder(name string) (model.MaterialFolder, error) {
	return s.CreateFolderInFolder(name, "")
}

func (s *MaterialService) CreateFolderInFolder(name, parentID string) (model.MaterialFolder, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.MaterialFolder{}, errors.New("请输入文件夹名称")
	}
	if err := checkMaterialFolderID(parentID); err != nil {
		return model.MaterialFolder{}, err
	}
	folder := model.MaterialFolder{ID: uuid.NewString(), Name: name, ParentID: parentID, CreatedAt: time.Now().UTC()}
	err := s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		if err := requireActiveMaterialFolder(ctx, tx, parentID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO material_folders (id,name,parent_id,created_at) VALUES (?,?,?,?)`, folder.ID, folder.Name, folder.ParentID, folder.CreatedAt)
		return err
	})
	return folder, err
}

func (s *MaterialService) RenameFolder(id, newName string) (model.MaterialFolder, error) {
	newName = strings.TrimSpace(newName)
	if !validID(id) || newName == "" {
		return model.MaterialFolder{}, errors.New("请提供有效的文件夹和名称")
	}
	var folder model.MaterialFolder
	err := s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE material_folders SET name=? WHERE id=? AND COALESCE(is_deleted,0)=0`, newName, id)
		if err := changed(result, err, "可用文件夹"); err != nil {
			return err
		}
		folder, err = scanMaterialFolder(tx.QueryRowContext(ctx, folderSelect+` WHERE f.id=? GROUP BY f.id`, id))
		return err
	})
	return folder, err
}

func (s *MaterialService) ListMaterialsAndFolders(folderID string) (model.MaterialListing, error) {
	if err := checkMaterialFolderID(folderID); err != nil {
		return model.MaterialListing{}, err
	}
	ctx := s.w.ctx
	direction := materialSortDirection(s.MaterialSortOrder())
	tx, err := s.w.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.MaterialListing{}, err
	}
	defer tx.Rollback()
	out := model.MaterialListing{Folders: []model.MaterialFolder{}}
	if folderID == "" {
		out.Folders, err = materialFolderRows(ctx, tx, ` WHERE COALESCE(f.parent_id,'')='' AND COALESCE(f.is_deleted,0)=0 GROUP BY f.id`)
	} else {
		var folder model.MaterialFolder
		folder, err = scanMaterialFolder(tx.QueryRowContext(ctx, folderSelect+` WHERE f.id=? AND COALESCE(f.is_deleted,0)=0 GROUP BY f.id`, folderID))
		out.Folder = &folder
		if err == nil {
			out.Folders, err = materialFolderRows(ctx, tx, ` WHERE COALESCE(f.parent_id,'')=? AND COALESCE(f.is_deleted,0)=0 GROUP BY f.id`, folderID)
		}
	}
	if err != nil {
		return model.MaterialListing{}, missing(err, "可用文件夹")
	}
	out.Materials, err = materialRows(ctx, tx, activeMaterialPage, folderID)
	if err != nil {
		return model.MaterialListing{}, err
	}
	// One grouped query for the directory. Do not load full histories per card.
	rows, err := tx.QueryContext(ctx, `SELECT s.material_id, COUNT(*), COALESCE(strftime('%Y-%m-%dT%H:%M:%SZ',MAX(s.updated_at)), '')
		FROM sessions s JOIN materials m ON m.id=s.material_id
		WHERE COALESCE(m.folder_id,'')=? AND m.is_deleted=0
		AND EXISTS (SELECT 1 FROM segments WHERE session_id=s.id) GROUP BY s.material_id`, folderID)
	if err != nil {
		return model.MaterialListing{}, err
	}
	defer rows.Close()
	out.Activity = make(map[string]model.PracticeActivity)
	for rows.Next() {
		var id string
		var activity model.PracticeActivity
		if err := rows.Scan(&id, &activity.Count, &activity.Last); err != nil {
			return model.MaterialListing{}, err
		}
		out.Activity[id] = activity
	}
	if err := rows.Err(); err != nil {
		return model.MaterialListing{}, err
	}
	sortMaterialFolders(out.Folders, direction)
	sortMaterials(out.Materials, direction)
	err = tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM materials WHERE is_deleted=1)
		+(SELECT COUNT(*) FROM material_folders WHERE is_deleted=1)`).Scan(&out.TrashCount)
	if err != nil {
		return model.MaterialListing{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.MaterialListing{}, err
	}
	s.resolveMaterialListingPaths(out.Materials)
	return out, nil
}

func (s *MaterialService) ListFolderTree() ([]model.MaterialFolder, error) {
	direction := materialSortDirection(s.MaterialSortOrder())
	folders, err := materialFolderRows(s.w.ctx, s.w.db, ` WHERE COALESCE(f.is_deleted,0)=0 GROUP BY f.id`)
	if err != nil {
		return nil, err
	}
	return materialFolderTree(folders, direction), nil
}

func (s *MaterialService) resolveMaterialListingPaths(items []model.Material) {
	if len(items) == 0 {
		return
	}
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	dir := s.w.paths.LibraryDir()
	files, _, _ := openPlainStorageRoot(dir)
	if files != nil {
		defer files.Close()
	}
	for i := range items {
		locator := items[i].MediaPath
		if filepath.IsAbs(locator) {
			items[i].MediaPath = filepath.Clean(locator) // Explicit legacy external path.
			continue
		}
		items[i].MediaPath = ""
		name := materialLocatorName(locator)
		if files == nil || name == "" {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := files.Lstat(name)
		if errors.Is(err, os.ErrNotExist) || (err == nil && info.Mode().IsRegular()) {
			items[i].MediaPath = path
			continue
		}
		// A legacy relative link may still name a regular file in the library.
		// Use the same confined handle to resolve it, without following escapes.
		if err == nil && info.Mode().Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if target, err := files.Stat(name); err == nil && target.Mode().IsRegular() {
				items[i].MediaPath = path
			}
		}
	}
}

func (s *MaterialService) MoveMaterialToFolder(materialID, targetFolderID string) error {
	return s.MoveMaterials([]string{materialID}, targetFolderID)
}

func (s *MaterialService) MoveMaterials(materialIDs []string, targetFolderID string) error {
	if err := checkMaterialFolderID(targetFolderID); err != nil {
		return err
	}
	if len(materialIDs) == 0 {
		return errors.New("请至少选择一个素材")
	}
	seen := make(map[string]struct{}, len(materialIDs))
	for _, id := range materialIDs {
		if !validID(id) {
			return errors.New("素材编号无效")
		}
		if _, duplicate := seen[id]; duplicate {
			return errors.New("素材列表包含重复项目")
		}
		seen[id] = struct{}{}
	}
	return s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		if err := requireActiveMaterialFolder(ctx, tx, targetFolderID); err != nil {
			return err
		}
		for _, id := range materialIDs {
			result, err := tx.ExecContext(ctx, `UPDATE materials SET folder_id=? WHERE id=? AND COALESCE(is_deleted,0)=0`, targetFolderID, id)
			if err := changed(result, err, "可用素材"); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *MaterialService) SoftDeleteMaterial(id string) error {
	if !validID(id) {
		return errors.New("素材编号无效")
	}
	return s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE materials SET is_deleted=1,deleted_at=?,deleted_with_folder=0
			WHERE id=? AND COALESCE(is_deleted,0)=0`, time.Now().UTC(), id)
		return changed(result, err, "可用素材")
	})
}

func (s *MaterialService) SoftDeleteFolder(id string) error {
	if !validID(id) {
		return errors.New("文件夹编号无效")
	}
	return s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		at := time.Now().UTC()
		result, err := tx.ExecContext(ctx, `UPDATE material_folders SET is_deleted=1,deleted_at=? WHERE id=? AND COALESCE(is_deleted,0)=0`, at, id)
		if err := changed(result, err, "可用文件夹"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, folderSubtreeCTE+` UPDATE material_folders SET is_deleted=1,deleted_at=?
			WHERE id IN (SELECT id FROM folder_tree) AND COALESCE(is_deleted,0)=0`, id, at); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, folderSubtreeCTE+` UPDATE materials SET is_deleted=1,deleted_at=?,deleted_with_folder=1
			WHERE folder_id IN (SELECT id FROM folder_tree) AND COALESCE(is_deleted,0)=0`, id, at)
		return err
	})
}

func (s *MaterialService) SoftDeleteAllMaterials() error {
	return s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		at := time.Now().UTC()
		_, err := tx.ExecContext(ctx, `UPDATE materials SET is_deleted=1,deleted_at=?,deleted_with_folder=EXISTS
			(SELECT 1 FROM material_folders f WHERE f.id=materials.folder_id AND COALESCE(f.is_deleted,0)=0) WHERE COALESCE(is_deleted,0)=0`, at)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE material_folders SET is_deleted=1,deleted_at=? WHERE COALESCE(is_deleted,0)=0`, at)
		return err
	})
}

func (s *MaterialService) ListTrash() (model.MaterialTrash, error) {
	ctx := s.w.ctx
	tx, err := s.w.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.MaterialTrash{}, err
	}
	defer tx.Rollback()
	folders, err := materialFolderRows(ctx, tx, ` WHERE f.is_deleted=1 GROUP BY f.id ORDER BY `+materialDeletedDay("f.deleted_at")+` DESC,f.id`)
	if err != nil {
		return model.MaterialTrash{}, err
	}
	materials, err := materialRows(ctx, tx, ` WHERE m.is_deleted=1 ORDER BY `+materialDeletedDay("m.deleted_at")+` DESC,m.id`)
	if err != nil {
		return model.MaterialTrash{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.MaterialTrash{}, err
	}
	s.resolveMaterialListingPaths(materials)
	return model.MaterialTrash{Folders: folders, Materials: materials}, nil
}

func (s *MaterialService) RestoreMaterial(id string) error {
	if !validID(id) {
		return errors.New("素材编号无效")
	}
	return s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE materials SET is_deleted=0,deleted_at=NULL,deleted_with_folder=0,
			folder_id=CASE WHEN EXISTS (SELECT 1 FROM material_folders f WHERE f.id=materials.folder_id AND COALESCE(f.is_deleted,0)=0)
			THEN folder_id ELSE '' END WHERE id=? AND is_deleted=1`, id)
		return changed(result, err, "回收站中的素材")
	})
}

func (s *MaterialService) RestoreFolder(id string) error {
	if !validID(id) {
		return errors.New("文件夹编号无效")
	}
	return s.mutate(func(ctx context.Context, tx *sql.Tx) error {
		var deletedAtRaw sql.NullString
		var parentID string
		if err := tx.QueryRowContext(ctx, `SELECT CAST(deleted_at AS TEXT),COALESCE(parent_id,'') FROM material_folders WHERE id=? AND is_deleted=1`, id).Scan(&deletedAtRaw, &parentID); err != nil {
			return missing(err, "回收站中的文件夹")
		}
		if parentID != "" {
			if err := requireActiveMaterialFolder(ctx, tx, parentID); err != nil {
				parentID = ""
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE material_folders SET is_deleted=0,deleted_at=NULL,parent_id=? WHERE id=? AND is_deleted=1`, parentID, id)
		if err := changed(result, err, "回收站中的文件夹"); err != nil {
			return err
		}
		var deletedAtArg any
		if deletedAtRaw.Valid {
			deletedAtArg = deletedAtRaw.String
		}
		if _, err := tx.ExecContext(ctx, folderSubtreeCTE+` UPDATE material_folders SET is_deleted=0,deleted_at=NULL
			WHERE id IN (SELECT id FROM folder_tree) AND is_deleted=1 AND CAST(deleted_at AS TEXT) IS ?`, id, deletedAtArg); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, folderSubtreeCTE+` UPDATE materials SET is_deleted=0,deleted_at=NULL,deleted_with_folder=0
			WHERE folder_id IN (SELECT id FROM folder_tree) AND is_deleted=1 AND deleted_with_folder=1 AND CAST(deleted_at AS TEXT) IS ?`, id, deletedAtArg)
		return err
	})
}
