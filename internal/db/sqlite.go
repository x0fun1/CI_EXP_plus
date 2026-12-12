package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"ci-trainer/internal/model"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    media_path TEXT NOT NULL,
    media_type TEXT NOT NULL,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'draft',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS segments (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    seq_index INTEGER NOT NULL,
    source_start_ms INTEGER NOT NULL,
    source_end_ms INTEGER NOT NULL,
    source_text TEXT DEFAULT '',
    target_audio_path TEXT DEFAULT '',
    target_duration_ms INTEGER DEFAULT 0,
    target_text TEXT DEFAULT '',
    asr_status TEXT NOT NULL DEFAULT 'pending',
    ai_feedback_json TEXT DEFAULT '',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_segments_session_seq ON segments(session_id, seq_index);
CREATE TABLE IF NOT EXISTS llm_profiles (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL,
    base_url TEXT NOT NULL,
    api_key TEXT DEFAULT '',
    model_name TEXT NOT NULL,
    max_context_tokens INTEGER DEFAULT 8192,
    context_window_segments INTEGER DEFAULT 2,
    temperature REAL DEFAULT 0.2,
    max_output_tokens INTEGER DEFAULT 2048,
    is_default BOOLEAN DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS prompt_templates (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    system_prompt TEXT NOT NULL,
    user_prompt_template TEXT NOT NULL,
    is_default BOOLEAN DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);`

const schemaVersion = 10

func Open(ctx context.Context, path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	uri.RawQuery = url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(ON)", "synchronous(NORMAL)"},
		"_txlock": {"immediate"},
	}.Encode()
	conn, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(8)
	conn.SetMaxIdleConns(8)
	if err := backupBeforeMigration(ctx, conn, abs); err != nil {
		conn.Close()
		return nil, fmt.Errorf("升级前备份 SQLite: %w", err)
	}
	if err := migrate(ctx, conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("初始化 SQLite: %w", err)
	}
	return conn, nil
}

func migrate(ctx context.Context, conn *sql.DB) error {
	var mode string
	if err := conn.QueryRowContext(ctx, `PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		return err
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("数据库无法启用 WAL（当前为 %s）", mode)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("数据库版本 %d 高于此应用支持的版本 %d", version, schemaVersion)
	}
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return err
	}
	if version == 0 {
		if err := seedTemplates(ctx, tx); err != nil {
			return err
		}
	}
	if version < 2 {
		if err := migrateMaterialLibrary(ctx, tx); err != nil {
			return fmt.Errorf("升级素材库: %w", err)
		}
	}
	if version < 3 {
		if err := migratePracticePresets(ctx, tx); err != nil {
			return fmt.Errorf("升级练习与预设打点: %w", err)
		}
	}
	if version < 4 {
		if err := migrateReviewAudio(ctx, tx); err != nil {
			return fmt.Errorf("升级原译融合复盘: %w", err)
		}
	}
	if version < 5 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE materials RENAME COLUMN media_path TO stored_path;
ALTER TABLE materials ADD COLUMN legacy_external_path TEXT NOT NULL DEFAULT '';`); err != nil {
			return fmt.Errorf("升级可移植素材库: %w", err)
		}
	}
	if version < 6 {
		if _, err := tx.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS idx_materials_active_catalog
ON materials(COALESCE(folder_id,''), created_at DESC, id) WHERE COALESCE(is_deleted,0)=0;
PRAGMA user_version=6;`); err != nil {
			return fmt.Errorf("升级素材库目录索引: %w", err)
		}
	}
	if version < 7 {
		columns, err := tableColumns(ctx, tx, "material_folders")
		if err != nil {
			return fmt.Errorf("读取素材文件夹表结构: %w", err)
		}
		if !columns["parent_id"] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE material_folders ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("升级素材文件夹层级: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS idx_material_folders_parent_order
ON material_folders(parent_id, is_deleted, name COLLATE NOCASE, id);
PRAGMA user_version=7;`); err != nil {
			return fmt.Errorf("升级素材文件夹排序: %w", err)
		}
	}
	if version < 8 {
		columns, err := tableColumns(ctx, tx, "materials")
		if err != nil {
			return fmt.Errorf("读取素材表结构: %w", err)
		}
		if !columns["auto_marked"] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE materials ADD COLUMN auto_marked BOOLEAN NOT NULL DEFAULT 0`); err != nil {
				return fmt.Errorf("升级素材自动打点状态: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=8`); err != nil {
			return fmt.Errorf("记录素材自动打点版本: %w", err)
		}
	}
	if version < 9 {
		columns, err := tableColumns(ctx, tx, "sessions")
		if err != nil {
			return fmt.Errorf("读取练习表结构: %w", err)
		}
		if !columns["practice_mode"] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE sessions ADD COLUMN practice_mode TEXT NOT NULL
				DEFAULT 'consecutive' CHECK (practice_mode IN ('consecutive','simultaneous'))`); err != nil {
				return fmt.Errorf("升级练习模式: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=9`); err != nil {
			return fmt.Errorf("记录练习模式版本: %w", err)
		}
	}
	if version < 10 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS recording_drafts (
    session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    id TEXT UNIQUE NOT NULL,
    seq_index INTEGER NOT NULL,
    source_start_ms INTEGER NOT NULL,
    source_end_ms INTEGER NOT NULL,
    parts INTEGER NOT NULL,
    samples INTEGER NOT NULL,
    last_hash BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_material_created ON sessions(material_id,created_at DESC);
PRAGMA user_version=10;`); err != nil {
			return fmt.Errorf("升级分片录音与素材练习索引: %w", err)
		}
	}
	return tx.Commit()
}

func tableColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT lower(name) FROM pragma_table_info(?)`, table)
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

func migratePracticePresets(ctx context.Context, tx *sql.Tx) error {
	// Keep each session's material identity even after permanent deletion.
	// A NULL preset permits legacy fallback, while an explicit [] clears it.
	_, err := tx.ExecContext(ctx, `
ALTER TABLE sessions ADD COLUMN material_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN cue_points_json TEXT;
ALTER TABLE materials ADD COLUMN cue_points_json TEXT;
CREATE INDEX IF NOT EXISTS idx_materials_path ON materials(media_path);
UPDATE sessions SET material_id=(
    SELECT m.id FROM materials m WHERE m.media_path=sessions.media_path ORDER BY m.id LIMIT 1
) WHERE EXISTS (SELECT 1 FROM materials m WHERE m.media_path=sessions.media_path);`)
	return err
}

func migrateReviewAudio(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
ALTER TABLE sessions ADD COLUMN merged_audio_path TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN review_model_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN review_model_name TEXT NOT NULL DEFAULT '';
ALTER TABLE segments ADD COLUMN merged_source_start_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE segments ADD COLUMN merged_source_end_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE segments ADD COLUMN merged_target_start_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE segments ADD COLUMN merged_target_end_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE segments ADD COLUMN merged_source_end_sample INTEGER NOT NULL DEFAULT 0;
ALTER TABLE segments ADD COLUMN merged_target_end_sample INTEGER NOT NULL DEFAULT 0;
UPDATE segments SET asr_status='pending' WHERE asr_status='processing';`)
	return err
}

func seedTemplates(ctx context.Context, tx *sql.Tx) error {
	const userPrompt = `参考语境（前序原文，仅供理解指代）：
{{context_history}}

本段原文：
{{source_text}}

本段译文：
{{target_text}}`
	templates := []model.PromptTemplate{
		{
			ID: "267d1bcd-6c70-4ddc-9cc3-8c300c159010", Name: "CATTI 二口标准", IsDefault: true,
			SystemPrompt:       "你是一名 CATTI 二级交替传译考官。按信息准确与完整（60 分）、语言表达（25 分）、衔接与交际效果（15 分）给出 0–100 分的练习评分。核对数字、专名、否定、因果与态度，用原译文本举证。不要把语境中的前段内容列为本段漏译。给出与译文同语种的完整参考译文。仅根据文稿评价，勿推断实际停顿时长。",
			UserPromptTemplate: userPrompt,
		},
		{
			ID: "267d1bcd-6c70-4ddc-9cc3-8c300c159011", Name: "商务口译流畅度优化",
			SystemPrompt:       "你是一名商务交传教练。先检查人名、数字、时间、条件与承诺是否准确，再评价措辞、句子长短、衔接、语域以及文稿可见的口头禅。区分信息错误与风格偏好。给出具体可练习的建议以及与译文同语种、自然得体的完整参考译文。仅根据文稿评价，勿推断实际停顿时长。",
			UserPromptTemplate: userPrompt,
		},
	}
	for _, t := range templates {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO prompt_templates
			(id,name,system_prompt,user_prompt_template,is_default)
			VALUES (?,?,?,?,? AND NOT EXISTS (SELECT 1 FROM prompt_templates WHERE is_default=1))`,
			t.ID, t.Name, t.SystemPrompt, t.UserPromptTemplate, t.IsDefault); err != nil {
			return err
		}
	}
	return nil
}
