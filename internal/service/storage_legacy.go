package service

import (
	"ci-trainer/internal/fileio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"ci-trainer/internal/config"
	"ci-trainer/internal/db"
)

// First-run adoption copies the previous database and managed files. The old
// installation is never destroyed; it remains a recovery copy for the upgrade.
func importLegacyWorkspace(ctx context.Context, paths *config.Paths, legacyRoot string) (err error) {
	if legacyRoot == "" || config.SameDirectory(legacyRoot, paths.DataDir) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(paths.DataDir, "data.db")); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	legacyDB := filepath.Join(legacyRoot, "data.db")
	info, err := os.Lstat(legacyDB)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("无法读取旧版数据库 %s: %w", legacyDB, errors.Join(err, errors.New("数据库必须是普通文件")))
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("导入旧版数据失败，旧数据仍在 %s: %w", legacyRoot, err)
		}
	}()
	if err := os.MkdirAll(paths.AppRoot, 0700); err != nil {
		return fmt.Errorf("创建应用数据根目录: %w", err)
	}
	if err := checkEmptyPortableData(paths.DataDir); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(paths.AppRoot, ".ci-upgrade-*")
	if err != nil {
		return fmt.Errorf("无法在应用旁创建迁移目录，请确认应用目录可写: %w", err)
	}
	defer os.RemoveAll(stage)
	if err := snapshotLegacyDB(ctx, legacyDB, filepath.Join(stage, "data.db")); err != nil {
		return err
	}
	for _, name := range []string{"sessions", "models", "bin", "backups"} {
		from := filepath.Join(legacyRoot, name)
		if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		copied, err := copyVerifiedTree(ctx, from, filepath.Join(stage, name))
		if err != nil {
			return err
		}
		copied.close()
	}
	if err := copyLegacySettings(legacyRoot, stage); err != nil {
		return err
	}
	var libraryCopy *verifiedTreeCopy
	from := legacyLibrarySource(legacyRoot, paths)
	if from != "" {
		if _, readErr := os.Lstat(from); readErr == nil {
			libraryCopy, err = copyVerifiedTree(ctx, from, paths.DefaultLibraryDir)
			if err != nil {
				return err
			}
			defer func() {
				if err != nil {
					err = errors.Join(err, libraryCopy.rollback())
				}
				libraryCopy.close()
			}()
			if err := libraryCopy.validate(ctx); err != nil {
				return err
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Remove only a previously empty destination directory, never its content.
	if err := checkEmptyPortableData(paths.DataDir); err != nil {
		return err
	}
	if err := os.Remove(paths.DataDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(stage, paths.DataDir)
}

func checkEmptyPortableData(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("便携数据目录 %s 不是普通目录", dir)
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	_, readErr := f.Readdirnames(1)
	closeErr := f.Close()
	if readErr == nil {
		return fmt.Errorf("便携数据目录 %s 已有文件，无法自动合并两份数据", dir)
	}
	if !errors.Is(readErr, io.EOF) {
		return errors.Join(readErr, closeErr)
	}
	return closeErr
}

func snapshotLegacyDB(ctx context.Context, source, destination string) error {
	old, err := os.OpenRoot(filepath.Dir(source))
	if err != nil {
		return err
	}
	defer old.Close()
	// Even a read-only SQLite connection can write WAL index sidecars. Copy
	// the database and journals as files and let SQLite recover the copy only.
	type capturedFile struct {
		suffix string
		info   os.FileInfo
		digest [sha256.Size]byte
	}
	captured := []capturedFile{{}, {suffix: "-wal"}, {suffix: "-journal"}}
	name := filepath.Base(source)
	for i := range captured {
		entry := &captured[i]
		entry.info, err = old.Lstat(name + entry.suffix)
		if err != nil && (i == 0 || !errors.Is(err, os.ErrNotExist)) {
			return err
		}
	}
	buffer := make([]byte, 1<<20)
	for i := range captured {
		entry := &captured[i]
		if entry.info == nil {
			continue
		}
		entry.digest, err = copySQLFile(ctx, old, name+entry.suffix, destination+entry.suffix, entry.info, buffer)
		if err != nil {
			return fmt.Errorf("复制旧版 SQLite 文件: %w", err)
		}
	}
	for _, entry := range captured {
		if entry.info == nil {
			if _, err := old.Lstat(name + entry.suffix); !errors.Is(err, os.ErrNotExist) {
				return errors.New("旧版数据库在复制期间发生变化，请退出旧版应用后重试")
			}
			continue
		}
		digest, _, err := hashStorageFile(ctx, old, name+entry.suffix, entry.info, buffer)
		if err != nil || digest != entry.digest {
			return errors.Join(errors.New("旧版数据库在复制期间发生变化，请退出旧版应用后重试"), err)
		}
	}
	staged, err := db.Open(ctx, destination)
	if err != nil {
		return fmt.Errorf("恢复旧版 SQLite 快照: %w", err)
	}
	var check string
	err = staged.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&check)
	if err == nil && check != "ok" {
		err = fmt.Errorf("旧版 SQLite 快照校验失败: %s", check)
	}
	return errors.Join(err, staged.Close())
}

func copySQLFile(ctx context.Context, old *os.Root, name, path string, info os.FileInfo, buffer []byte) (sum [sha256.Size]byte, err error) {
	in, _, err := openStorageRegular(old, name, info)
	if err != nil {
		return sum, err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return sum, err
	}
	digest := sha256.New()
	n, copyErr := io.CopyBuffer(io.MultiWriter(out, digest), fileio.Reader{Context: ctx, Source: in}, buffer)
	if copyErr == nil && n != info.Size() {
		copyErr = errors.New("复制期间旧版数据库文件大小发生变化")
	}
	if copyErr == nil {
		copyErr = out.Sync()
	}
	copy(sum[:], digest.Sum(nil))
	return sum, errors.Join(copyErr, out.Close())
}

func legacyLibrarySource(legacyRoot string, paths *config.Paths) string {
	if paths.LegacyLibraryDir == "" {
		return filepath.Join(legacyRoot, "materials")
	}
	var previous struct {
		LibraryPath string `json:"library_path"`
	}
	data, err := os.ReadFile(filepath.Join(legacyRoot, "config.json"))
	if err == nil {
		if err := json.Unmarshal(data, &previous); err != nil {
			return paths.LegacyLibraryDir
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return paths.LegacyLibraryDir
	}
	if previous.LibraryPath != "" && !config.SameDirectory(previous.LibraryPath, paths.LegacyLibraryDir) {
		return ""
	}
	return paths.LegacyLibraryDir
}

func copyLegacySettings(source, destination string) error {
	old, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer old.Close()
	for _, name := range []string{"config.json", "settings.json", "asr-models.json", "credentials.key", "material-library-preferences.json"} {
		info, err := old.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		const limit = 1 << 20
		if !info.Mode().IsRegular() || info.Size() > limit {
			return fmt.Errorf("旧版配置文件 %s 不可用", name)
		}
		file, _, err := openStorageRegular(old, name, info)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(file, limit+1))
		if err := errors.Join(readErr, file.Close()); err != nil {
			return err
		}
		if len(data) > limit {
			return fmt.Errorf("旧版配置文件 %s 超出大小限制", name)
		}
		if err := fileio.WriteAtomic(filepath.Join(destination, name), data); err != nil {
			return err
		}
	}
	return nil
}
