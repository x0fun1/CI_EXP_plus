package db

import (
	"context"
	"database/sql"

	"ci-trainer/internal/model"
)

type Scanner interface {
	Scan(...any) error
}

type Reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const sessionColumns = `s.id,s.title,
	CASE WHEN s.material_id='' THEN s.media_path ELSE COALESCE(NULLIF(m.stored_path,''),m.legacy_external_path,'') END,
	s.media_type,s.duration_ms,s.status,s.created_at,s.updated_at,s.material_id,s.merged_audio_path,s.practice_mode`
const sessionTables = ` FROM sessions s LEFT JOIN materials m ON m.id=s.material_id`
const segmentColumns = `id,session_id,seq_index,source_start_ms,source_end_ms,
	COALESCE(source_text,''),COALESCE(target_audio_path,''),COALESCE(target_duration_ms,0),
	COALESCE(target_text,''),asr_status,COALESCE(ai_feedback_json,''),created_at,
	merged_source_start_ms,merged_source_end_ms,merged_target_start_ms,merged_target_end_ms,merged_source_end_sample,merged_target_end_sample`
const ProfileColumns = `id,name,protocol,base_url,COALESCE(api_key,''),model_name,
	COALESCE(max_context_tokens,8192),COALESCE(context_window_segments,2),COALESCE(temperature,0.2),
	COALESCE(max_output_tokens,2048),COALESCE(is_default,0)`
const TemplateColumns = `id,name,system_prompt,user_prompt_template,COALESCE(is_default,0)`

func sessionFields(v *model.Session) []any {
	return []any{&v.ID, &v.Title, &v.MediaPath, &v.MediaType, &v.DurationMs, &v.Status, &v.CreatedAt, &v.UpdatedAt, &v.MaterialID, &v.MergedAudioPath, &v.PracticeMode}
}

func Session(ctx context.Context, q Reader, id string) (model.Session, error) {
	var s model.Session
	err := q.QueryRowContext(ctx, `SELECT `+sessionColumns+sessionTables+` WHERE s.id=?`, id).Scan(sessionFields(&s)...)
	return s, err
}

func Sessions(ctx context.Context, q Reader) ([]model.SessionSummary, error) {
	return listSessions(ctx, q, ` ORDER BY s.updated_at DESC,s.rowid DESC`)
}

func MaterialSessions(ctx context.Context, q Reader, id string) ([]model.SessionSummary, error) {
	return listSessions(ctx, q, ` WHERE s.material_id=? ORDER BY s.created_at DESC,s.rowid DESC`, id)
}

func listSessions(ctx context.Context, q Reader, suffix string, args ...any) ([]model.SessionSummary, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+sessionColumns+`,
		(SELECT COUNT(*) FROM segments WHERE session_id=s.id),
		COALESCE((SELECT source_end_ms FROM segments WHERE session_id=s.id ORDER BY seq_index DESC LIMIT 1),0)`+sessionTables+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.SessionSummary{}
	for rows.Next() {
		var s model.SessionSummary
		if err := rows.Scan(append(sessionFields(&s.Session), &s.SegmentCount, &s.SavedEndMs)...); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func scanSegment(row Scanner) (model.Segment, error) {
	var s model.Segment
	err := row.Scan(&s.ID, &s.SessionID, &s.SeqIndex, &s.SourceStartMs, &s.SourceEndMs, &s.SourceText,
		&s.TargetAudioPath, &s.TargetDurationMs, &s.TargetText, &s.ASRStatus, &s.AIFeedbackJSON, &s.CreatedAt,
		&s.MergedSourceStartMs, &s.MergedSourceEndMs, &s.MergedTargetStartMs, &s.MergedTargetEndMs,
		&s.MergedSourceEndSample, &s.MergedTargetEndSample)
	return s, err
}

func Segment(ctx context.Context, q Reader, id string) (model.Segment, error) {
	return scanSegment(q.QueryRowContext(ctx, `SELECT `+segmentColumns+` FROM segments WHERE id=?`, id))
}

func Segments(ctx context.Context, q Reader, sessionID string) ([]model.Segment, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+segmentColumns+` FROM segments WHERE session_id=? ORDER BY seq_index`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Segment{}
	for rows.Next() {
		s, err := scanSegment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func ScanProfile(row Scanner) (model.LLMProfile, error) {
	var p model.LLMProfile
	err := row.Scan(&p.ID, &p.Name, &p.Protocol, &p.BaseURL, &p.APIKey, &p.ModelName, &p.MaxContextTokens,
		&p.ContextWindowSegments, &p.Temperature, &p.MaxOutputTokens, &p.IsDefault)
	return p, err
}

func ScanTemplate(row Scanner) (model.PromptTemplate, error) {
	var t model.PromptTemplate
	err := row.Scan(&t.ID, &t.Name, &t.SystemPrompt, &t.UserPromptTemplate, &t.IsDefault)
	return t, err
}
