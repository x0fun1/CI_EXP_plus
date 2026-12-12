package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenBacksUpBeforeVersionedMigrationAndRetainsFive(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "data.db")
	current, err := Open(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := current.Exec(`INSERT INTO material_folders (id,name,parent_id) VALUES ('folder','Old folder','')`); err != nil {
		t.Fatal(err)
	}
	if _, err := current.Exec(`DROP INDEX idx_material_folders_parent_order;
ALTER TABLE material_folders DROP COLUMN parent_id;
PRAGMA user_version=6;`); err != nil {
		t.Fatal(err)
	}
	if err := current.Close(); err != nil {
		t.Fatal(err)
	}

	backupDir := filepath.Join(filepath.Dir(databasePath), "backups")
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 7 {
		name := fmt.Sprintf("app_v%d_%s.db", i, time.Date(2020, 1, 1+i, 0, 0, 0, i, time.UTC).Format("20060102T150405.000000000Z"))
		if err := os.WriteFile(filepath.Join(backupDir, name), []byte("old backup"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	upgraded, err := Open(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := upgraded.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("upgraded version = %d, err = %v", version, err)
	}
	var parentID string
	if err := upgraded.QueryRow(`SELECT parent_id FROM material_folders WHERE id='folder'`).Scan(&parentID); err != nil || parentID != "" {
		t.Fatalf("existing folder should migrate to root: parent=%q, err=%v", parentID, err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}

	backups, err := os.ReadDir(backupDir)
	if err != nil || len(backups) != retainedUpgradeBackups {
		t.Fatalf("retained backups = %d, err = %v", len(backups), err)
	}
	var snapshot string
	for _, entry := range backups {
		if _, _, ok := parseUpgradeBackup(entry.Name()); ok && filepath.Ext(entry.Name()) == ".db" {
			snapshot = filepath.Join(backupDir, entry.Name())
		}
	}
	if snapshot == "" {
		t.Fatal("upgrade did not create a versioned backup")
	}
	check, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	if err := check.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 6 {
		t.Fatalf("backup schema version = %d, err = %v", version, err)
	}
	var folders int
	if err := check.QueryRow(`SELECT COUNT(*) FROM material_folders WHERE id='folder' AND name='Old folder'`).Scan(&folders); err != nil || folders != 1 {
		t.Fatalf("backup did not preserve old data: count=%d, err=%v", folders, err)
	}
	var quickCheck string
	if err := check.QueryRow(`PRAGMA quick_check`).Scan(&quickCheck); err != nil || quickCheck != "ok" {
		t.Fatalf("backup integrity = %q, err = %v", quickCheck, err)
	}

	current, err = Open(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	backups, err = os.ReadDir(backupDir)
	if err != nil || len(backups) != retainedUpgradeBackups {
		t.Fatalf("opening the current schema should not create another backup: count=%d, err=%v", len(backups), err)
	}
}

func TestPruneUpgradeBackupsLeavesUnrecognizedFiles(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"app_v7_incomplete.db", "readme.txt", "app_v7_20260101T000000.000000000Z.db"} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte("preserve"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneUpgradeBackups(directory); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app_v7_incomplete.db", "readme.txt", "app_v7_20260101T000000.000000000Z.db"} {
		if _, err := os.Stat(filepath.Join(directory, name)); err != nil {
			t.Fatalf("pruning removed an unrecognized or retained file %s: %v", name, err)
		}
	}
}
