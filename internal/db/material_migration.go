package db

import (
	"context"
	"database/sql"
)

const materialLibrarySchema = `
CREATE TABLE IF NOT EXISTS material_folders (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    is_deleted BOOLEAN DEFAULT 0,
    deleted_at DATETIME,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS materials (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    media_path TEXT NOT NULL,
    media_type TEXT NOT NULL,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);`

func migrateMaterialLibrary(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, materialLibrarySchema); err != nil {
		return err
	}
	columns, err := materialColumns(ctx, tx)
	if err != nil {
		return err
	}
	for _, column := range []struct {
		name       string
		definition string
	}{
		{"folder_id", `TEXT DEFAULT ''`},
		{"is_deleted", `BOOLEAN DEFAULT 0`},
		{"deleted_at", `DATETIME`},
		// A folder restore should only undo the deletion caused by trashing it.
		{"deleted_with_folder", `BOOLEAN NOT NULL DEFAULT 0`},
	} {
		if !columns[column.name] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE materials ADD COLUMN `+column.name+` `+column.definition); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS idx_materials_folder_state ON materials(folder_id, is_deleted, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_materials_deleted_at ON materials(is_deleted, deleted_at DESC);
CREATE INDEX IF NOT EXISTS idx_material_folders_deleted_at ON material_folders(is_deleted, deleted_at DESC);`)
	return err
}

func materialColumns(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT lower(name) FROM pragma_table_info('materials')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}
