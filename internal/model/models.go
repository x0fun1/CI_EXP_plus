package model

import "time"

const (
	Consecutive  = "consecutive"
	Simultaneous = "simultaneous"
)

type Session struct {
	ID              string    `json:"id" db:"id"`
	PracticeMode    string    `json:"practiceMode" db:"practice_mode"`
	MaterialID      string    `json:"materialId" db:"material_id"`
	Title           string    `json:"title" db:"title"`
	MediaPath       string    `json:"mediaPath" db:"media_path"`
	MediaType       string    `json:"mediaType" db:"media_type"`
	MergedAudioPath string    `json:"mergedAudioPath" db:"merged_audio_path"`
	DurationMs      int64     `json:"durationMs" db:"duration_ms"`
	Status          string    `json:"status" db:"status"`
	CreatedAt       time.Time `json:"createdAt" db:"created_at"`
	UpdatedAt       time.Time `json:"updatedAt" db:"updated_at"`
}

type SessionSummary struct {
	Session
	SegmentCount int   `json:"segmentCount"`
	SavedEndMs   int64 `json:"savedEndMs"`
}

type Segment struct {
	ID                    string    `json:"id" db:"id"`
	SessionID             string    `json:"sessionId" db:"session_id"`
	SeqIndex              int       `json:"seqIndex" db:"seq_index"`
	SourceStartMs         int64     `json:"sourceStartMs" db:"source_start_ms"`
	SourceEndMs           int64     `json:"sourceEndMs" db:"source_end_ms"`
	SourceText            string    `json:"sourceText" db:"source_text"`
	TargetAudioPath       string    `json:"targetAudioPath" db:"target_audio_path"`
	TargetDurationMs      int64     `json:"targetDurationMs" db:"target_duration_ms"`
	TargetText            string    `json:"targetText" db:"target_text"`
	ASRStatus             string    `json:"asrStatus" db:"asr_status"`
	AIFeedbackJSON        string    `json:"aiFeedbackJson" db:"ai_feedback_json"`
	CreatedAt             time.Time `json:"createdAt" db:"created_at"`
	MergedSourceStartMs   int64     `json:"mergedSourceStartMs" db:"merged_source_start_ms"`
	MergedSourceEndMs     int64     `json:"mergedSourceEndMs" db:"merged_source_end_ms"`
	MergedTargetStartMs   int64     `json:"mergedTargetStartMs" db:"merged_target_start_ms"`
	MergedTargetEndMs     int64     `json:"mergedTargetEndMs" db:"merged_target_end_ms"`
	MergedSourceEndSample int64     `json:"-" db:"merged_source_end_sample"`
	MergedTargetEndSample int64     `json:"-" db:"merged_target_end_sample"`
}

type LLMProfile struct {
	ID                    string  `json:"id" db:"id"`
	Name                  string  `json:"name" db:"name"`
	Protocol              string  `json:"protocol" db:"protocol"`
	BaseURL               string  `json:"baseUrl" db:"base_url"`
	APIKey                string  `json:"apiKey" db:"api_key"`
	ModelName             string  `json:"modelName" db:"model_name"`
	MaxContextTokens      int     `json:"maxContextTokens" db:"max_context_tokens"`
	ContextWindowSegments int     `json:"contextWindowSegments" db:"context_window_segments"`
	Temperature           float64 `json:"temperature" db:"temperature"`
	MaxOutputTokens       int     `json:"maxOutputTokens" db:"max_output_tokens"`
	IsDefault             bool    `json:"isDefault" db:"is_default"`
}

type PromptTemplate struct {
	ID                 string `json:"id" db:"id"`
	Name               string `json:"name" db:"name"`
	SystemPrompt       string `json:"systemPrompt" db:"system_prompt"`
	UserPromptTemplate string `json:"userPromptTemplate" db:"user_prompt_template"`
	IsDefault          bool   `json:"isDefault" db:"is_default"`
}

type AIFeedback struct {
	Score                int             `json:"score"`
	Omissions            []FeedbackIssue `json:"omissions"`
	Mistranslations      []FeedbackIssue `json:"mistranslations"`
	DeliverySuggestions  []string        `json:"deliverySuggestions"`
	ReferenceTranslation string          `json:"referenceTranslation"`
}

type FeedbackIssue struct {
	SourceSnippet string `json:"sourceSnippet"`
	TargetSnippet string `json:"targetSnippet"`
	Explanation   string `json:"explanation"`
}
