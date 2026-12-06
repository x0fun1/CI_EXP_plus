package service

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"ci-trainer/internal/model"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type StorageService struct{ w *Workspace }

func NewStorageService(w *Workspace) *StorageService { return &StorageService{w: w} }

func (s *StorageService) GetStorageInfo() (model.StorageInfo, error) {
	s.w.files.Lock()
	defer s.w.files.Unlock()
	return s.currentStorageInfo()
}

func (s *StorageService) currentStorageInfo() (model.StorageInfo, error) {
	if err := s.w.ctx.Err(); err != nil {
		return model.StorageInfo{}, err
	}
	dir := s.w.paths.LibraryDir()
	usage := &s.w.libraryUsage
	if usage.info.LibraryDir == dir && time.Now().Before(usage.expiresAt) {
		return usage.info, nil
	}
	size, err := storageDirectoryBytes(s.w.ctx, dir)
	if err != nil {
		return model.StorageInfo{}, fmt.Errorf("统计素材库占用: %w", err)
	}
	info := s.storageInfo(dir, size)
	usage.store(info)
	return info, nil
}

func (s *StorageService) storageInfo(dir string, size int64) model.StorageInfo {
	return model.StorageInfo{
		DataDir: s.w.paths.DataDir, LibraryDir: dir, DefaultLibraryDir: s.w.paths.DefaultLibraryDir,
		IsDefaultLibrary: sameStorageDirectory(dir, s.w.paths.DefaultLibraryDir), LibraryBytes: size,
	}
}

func (s *StorageService) PickLibraryFolder() (string, error) {
	if s.w.wails == nil {
		return "", errors.New("当前没有可以打开文件选择器的窗口")
	}
	options := wailsruntime.OpenDialogOptions{Title: "选择素材库文件夹", CanCreateDirectories: true}
	if dir := s.w.paths.LibraryDir(); isDirectory(dir) {
		options.DefaultDirectory = dir
	}
	return wailsruntime.OpenDirectoryDialog(s.w.wails, options)
}

func (s *StorageService) OpenLibraryFolder() error {
	s.w.libraryRead.RLock()
	defer s.w.libraryRead.RUnlock()
	return openStorageFolder(s.w.paths.LibraryDir())
}

func (s *StorageService) OpenDataFolder() error { return openStorageFolder(s.w.paths.DataDir) }

func openStorageFolder(dir string) error {
	if !isDirectory(dir) {
		return fmt.Errorf("无法打开目录 %q：目录不存在或不可访问", dir)
	}
	program := "xdg-open"
	switch runtime.GOOS {
	case "windows":
		program = "explorer.exe"
	case "darwin":
		program = "open"
	}
	cmd := exec.Command(program, dir)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开系统文件管理器: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (s *StorageService) ResetLibraryPathToDefault() (model.StorageInfo, error) {
	return s.ChangeLibraryPath(s.w.paths.DefaultLibraryDir)
}

func (s *StorageService) ChangeLibraryPath(newPath string) (result model.StorageInfo, err error) {
	if !s.w.libraryMigrating.CompareAndSwap(false, true) {
		return result, errors.New("素材库正在迁移，请稍候")
	}
	defer s.w.libraryMigrating.Store(false)
	s.w.files.Lock()
	defer s.w.files.Unlock()
	ctx := s.w.ctx
	if err := ctx.Err(); err != nil {
		return result, err
	}
	current := s.w.paths.LibraryDir()
	source, err := canonicalStorageDirectory(current)
	if err != nil {
		return result, fmt.Errorf("访问当前素材库: %w", err)
	}
	destination, err := canonicalStorageDirectory(newPath)
	if err != nil {
		return result, fmt.Errorf("访问目标素材库目录: %w", err)
	}
	if sameStorageDirectory(source, destination) {
		return s.currentStorageInfo()
	}
	if storageDirectoriesOverlap(source, destination) {
		return result, errors.New("新旧素材库目录不能互相包含，请选择另一个文件夹")
	}
	defaultDir, err := canonicalStorageDirectory(s.w.paths.DefaultLibraryDir)
	if err != nil {
		return result, fmt.Errorf("访问默认素材库目录: %w", err)
	}
	dataDir, err := canonicalStorageDirectory(s.w.paths.DataDir)
	if err != nil {
		return result, fmt.Errorf("访问软件数据目录: %w", err)
	}
	if !sameStorageDirectory(defaultDir, source) && storageDirectoriesOverlap(dataDir, source) {
		return result, errors.New("当前素材库与软件数据目录重叠，无法安全迁移")
	}
	if !sameStorageDirectory(defaultDir, destination) {
		if storageDirectoriesOverlap(dataDir, destination) {
			return result, errors.New("素材库不能包含软件数据目录，也不能位于软件数据目录内")
		}
		if storageDirectoriesOverlap(defaultDir, destination) {
			return result, errors.New("自定义素材库不能与默认素材库目录互相包含")
		}
	}
	if err := s.w.checkUnmanagedLibraryReferences(ctx, source, destination); err != nil {
		return result, err
	}

	receiptPath := filepath.Join(s.w.paths.DataDir, libraryMoveReceiptName)
	receipt, previous, resume, err := planLibraryMove(receiptPath, source, destination)
	if err != nil {
		return result, err
	}
	committed := false
	defer func() {
		if !committed && previous.ID != receipt.ID {
			err = errors.Join(err, saveLibraryMoveReceipt(receiptPath, previous))
		}
	}()
	copied, err := copyVerifiedTreeForMove(ctx, source, destination, receipt.ID, resume)
	if err != nil {
		return result, fmt.Errorf("迁移素材库: %w", err)
	}
	defer copied.close()
	defer func() {
		if !committed {
			err = migrationRollbackError(err, copied.rollback())
		}
	}()
	size, err := storageDirectoryBytes(ctx, destination)
	if err != nil {
		return result, fmt.Errorf("检查新素材库: %w", err)
	}
	if err := s.commitLibraryPath(copied, destination); err != nil {
		return result, fmt.Errorf("切换素材库位置: %w", err)
	}
	committed = true
	result = s.storageInfo(s.w.paths.LibraryDir(), size)
	s.w.libraryUsage.store(result)
	if err := copied.cleanSource(ctx); err != nil {
		result.CleanupWarning = fmt.Sprintf("素材库已迁移，但旧目录中有文件未能清理：%v", err)
	} else if err := saveLibraryMoveReceipt(receiptPath, libraryMoveReceipt{}); err != nil {
		result.CleanupWarning = fmt.Sprintf("素材库已迁移，但无法移除迁移记录：%v", err)
	}
	return result, nil
}

func (s *StorageService) commitLibraryPath(copied *verifiedTreeCopy, path string) error {
	// Existing media readers can keep using the source while it is copied.
	// Wait for any source extraction before switching the root.
	s.w.libraryRead.Lock()
	defer s.w.libraryRead.Unlock()
	if err := copied.validate(s.w.ctx); err != nil {
		return err
	}
	return s.w.paths.SetLibraryDir(path)
}
