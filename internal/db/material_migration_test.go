package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func versionOneDatabase(t *testing.T, statements string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(schema + ` PRAGMA user_version=1;` + statements); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenMigratesLibraryWithoutChangingLegacyPractice(t *testing.T) {
	path := versionOneDatabase(t, `
INSERT INTO sessions (id,title,media_path,media_type,status)
VALUES ('session','Legacy practice','D:/old/source.wav','audio','completed');
INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,target_audio_path)
VALUES ('segment','session',1,100,900,'D:/old/recording.wav');
INSERT INTO prompt_templates (id,name,system_prompt,user_prompt_template,is_default)
VALUES ('prompt','Legacy rubric','System','User',1);`)
	ctx := context.Background()
	conn, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var version int
	if err := conn.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	session, err := Session(ctx, conn, "session")
	if err != nil || session.MediaPath != "D:/old/source.wav" || session.Status != "completed" {
		t.Fatalf("legacy session changed: %+v, %v", session, err)
	}
	segment, err := Segment(ctx, conn, "segment")
	if err != nil || segment.SourceStartMs != 100 || segment.SourceEndMs != 900 || segment.TargetAudioPath != "D:/old/recording.wav" {
		t.Fatalf("legacy segment changed: %+v, %v", segment, err)
	}
	var templateCount int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM prompt_templates`).Scan(&templateCount); err != nil || templateCount != 1 {
		t.Fatalf("existing prompt templates changed: count = %d, err = %v", templateCount, err)
	}
	if _, err := conn.Exec(`INSERT INTO material_folders (id,name) VALUES ('folder','Practice');
INSERT INTO materials (id,name,stored_path,media_type) VALUES ('material','Audio','audio.wav','audio');`); err != nil {
		t.Fatal(err)
	}
	var folderID string
	var deleted, withFolder, autoMarked bool
	var deletedAt *time.Time
	if err := conn.QueryRow(`SELECT folder_id,is_deleted,deleted_at,deleted_with_folder,auto_marked FROM materials WHERE id='material'`).
		Scan(&folderID, &deleted, &deletedAt, &withFolder, &autoMarked); err != nil || folderID != "" || deleted || deletedAt != nil || withFolder || autoMarked {
		t.Fatalf("material defaults: folder = %q, deleted = %v, deleted at = %v, with folder = %v, auto marked = %v, err = %v", folderID, deleted, deletedAt, withFolder, autoMarked, err)
	}
}

func TestOpenAugmentsExistingMaterialTableWithoutResettingTrash(t *testing.T) {
	path := versionOneDatabase(t, materialLibrarySchema+`
ALTER TABLE materials ADD COLUMN folder_id TEXT DEFAULT '';
ALTER TABLE materials ADD COLUMN is_deleted BOOLEAN DEFAULT 0;
ALTER TABLE materials ADD COLUMN deleted_at DATETIME;
INSERT INTO material_folders (id,name) VALUES ('folder','Older folder');
INSERT INTO materials (id,name,media_path,media_type,size_bytes,folder_id,is_deleted,deleted_at)
VALUES ('material','Older audio','D:/managed/older.wav','audio',4096,'folder',1,'2026-07-01 01:02:03');`)
	for range 2 {
		conn, err := Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		var mediaPath, folderID string
		var size int64
		var deleted, withFolder bool
		var deletedAt *time.Time
		err = conn.QueryRow(`SELECT stored_path,folder_id,size_bytes,is_deleted,deleted_at,deleted_with_folder FROM materials WHERE id='material'`).
			Scan(&mediaPath, &folderID, &size, &deleted, &deletedAt, &withFolder)
		_ = conn.Close()
		if err != nil || mediaPath != "D:/managed/older.wav" || folderID != "folder" || size != 4096 || !deleted || deletedAt == nil || deletedAt.Day() != 1 || withFolder {
			t.Fatalf("existing material changed: path = %q, folder = %q, size = %d, deleted = %v, deleted at = %v, with folder = %v, err = %v", mediaPath, folderID, size, deleted, deletedAt, withFolder, err)
		}
	}
}

func TestOpenLinksVersionTwoPracticesByStoredMediaPath(t *testing.T) {
	path := versionOneDatabase(t, "")
	ctx := context.Background()
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	tx, err := legacy.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := migrateMaterialLibrary(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`
PRAGMA user_version=2;
INSERT INTO materials (id,name,media_path,media_type,is_deleted) VALUES ('linked','Old WAV','D:/app/materials/copy.wav','audio',1);
INSERT INTO sessions (id,title,media_path,media_type,status) VALUES
    ('managed','Managed practice','D:/app/materials/copy.wav','audio','completed'),
    ('legacy','External practice','D:/old/source.wav','audio','completed');`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	conn, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	managed, err := Session(ctx, conn, "managed")
	if err != nil || managed.MaterialID != "linked" || managed.Status != "completed" {
		t.Fatalf("managed practice not linked: %+v, %v", managed, err)
	}
	external, err := Session(ctx, conn, "legacy")
	if err != nil || external.MaterialID != "" || external.MediaPath != "D:/old/source.wav" {
		t.Fatalf("external practice changed: %+v, %v", external, err)
	}
	var sessionCues, materialCues sql.NullString
	if err := conn.QueryRow(`SELECT s.cue_points_json,m.cue_points_json FROM sessions s JOIN materials m ON m.id=s.material_id WHERE s.id='managed'`).
		Scan(&sessionCues, &materialCues); err != nil || sessionCues.Valid || materialCues.Valid {
		t.Fatalf("migration should leave prior presets unset: session=%+v, material=%+v, err=%v", sessionCues, materialCues, err)
	}
	if _, err := conn.Exec(`DELETE FROM materials WHERE id='linked'`); err != nil {
		t.Fatal(err)
	}
	managed, err = Session(ctx, conn, "managed")
	if err != nil || managed.MaterialID != "linked" || managed.MediaPath != "" {
		t.Fatalf("purge did not retain prior practice identity: %+v, %v", managed, err)
	}
}
