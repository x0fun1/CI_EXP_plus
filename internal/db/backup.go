package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const retainedUpgradeBackups = 5

func backupBeforeMigration(ctx context.Context, database *sql.DB, databasePath string) error {
	connection, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()

	var version int
	if err := connection.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version >= schemaVersion {
		return nil
	}
	var tables int
	if err := connection.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		return nil
	}

	backupDir := filepath.Join(filepath.Dir(databasePath), "backups")
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return fmt.Errorf("创建备份目录: %w", err)
	}
	info, err := os.Lstat(backupDir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("备份目录必须是普通目录")
	}
	backupPath, err := uniqueBackupPath(backupDir, version)
	if err != nil {
		return err
	}
	query := `VACUUM INTO '` + strings.ReplaceAll(backupPath, "'", "''") + `'`
	if _, err := connection.ExecContext(ctx, query); err != nil {
		_ = os.Remove(backupPath)
		return fmt.Errorf("生成 SQLite 一致性快照: %w", err)
	}
	if err := pruneUpgradeBackups(backupDir); err != nil {
		return fmt.Errorf("清理旧版 SQLite 备份: %w", err)
	}
	return nil
}

func uniqueBackupPath(directory string, version int) (string, error) {
	for attempt := range 1000 {
		stamp := time.Now().UTC().Add(time.Duration(attempt) * time.Nanosecond).Format("20060102T150405.000000000Z")
		candidate := filepath.Join(directory, fmt.Sprintf("app_v%d_%s.db", version, stamp))
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("无法分配唯一的数据库备份名称")
}

func pruneUpgradeBackups(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	var backups []string
	for _, entry := range entries {
		name := entry.Name()
		if !isUpgradeBackup(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			backups = append(backups, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(backups)))
	for _, name := range backups[min(retainedUpgradeBackups, len(backups)):] {
		if err := os.Remove(filepath.Join(directory, name)); err != nil {
			return err
		}
	}
	return nil
}

func isUpgradeBackup(name string) bool {
	if !strings.HasPrefix(name, "app_v") || !strings.HasSuffix(name, ".db") {
		return false
	}
	withoutExtension := strings.TrimSuffix(strings.TrimPrefix(name, "app_v"), ".db")
	versionAndStamp := strings.SplitN(withoutExtension, "_", 2)
	if len(versionAndStamp) != 2 {
		return false
	}
	version, err := strconv.Atoi(versionAndStamp[0])
	if err != nil || version < 0 {
		return false
	}
	_, err = time.Parse("20060102T150405.000000000Z", versionAndStamp[1])
	return err == nil
}
