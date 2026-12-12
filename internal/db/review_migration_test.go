package db

import (
	"context"
	"database/sql"
	"testing"
)

func TestReviewMigrationPreservesExistingTranscriptsAndResetsLegacyProcessing(t *testing.T) {
	path := versionOneDatabase(t, "")
	ctx := context.Background()
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	tx, err := legacy.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := migrateMaterialLibrary(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := migratePracticePresets(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`
PRAGMA user_version=3;
INSERT INTO sessions (id,title,media_path,media_type,status) VALUES ('old','Earlier practice','D:/old.wav','audio','completed');
INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,source_text,target_text,asr_status,ai_feedback_json) VALUES
    ('done','old',1,0,1000,'before','after','done','{"score":80}'),
    ('interrupted','old',2,1000,2000,'','','processing','');`); err != nil {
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
	session, err := Session(ctx, conn, "old")
	if err != nil || session.Status != "completed" || session.MergedAudioPath != "" || session.PracticeMode != "consecutive" {
		t.Fatalf("legacy session should have no merged cache: %+v, %v", session, err)
	}
	old, err := Segments(ctx, conn, "old")
	if err != nil || len(old) != 2 {
		t.Fatalf("legacy segments: %+v, %v", old, err)
	}
	if old[0].ASRStatus != "done" || old[0].SourceText != "before" || old[0].TargetText != "after" || old[0].AIFeedbackJSON != `{"score":80}` ||
		old[0].MergedSourceEndSample != 0 || old[1].ASRStatus != "pending" {
		t.Fatalf("premature migration of transcript state: %+v", old)
	}
}
