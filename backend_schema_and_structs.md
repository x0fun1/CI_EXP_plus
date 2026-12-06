# 后端数据库表结构与 Go 核心数据结构设计

本文档定义了交替传译练习软件的本地 SQLite 数据库表结构、Golang 核心业务实体（Structs）以及 Wails 前后端通信服务接口边界。

---

## 1. SQLite 数据库表结构 (DDL)

数据库文件默认存储于用户本地应用数据目录（如 `~/.ci-trainer/data.db`），开启 `WAL` 模式以支持后台 ASR 协程与前端查询的高并发读写。

```sql
-- 1. 练习场次表 (sessions)
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,                    -- UUID
    title TEXT NOT NULL,                    -- 练习标题（默认取文件名）
    media_path TEXT NOT NULL,               -- 原声文件本地绝对路径
    media_type TEXT NOT NULL,               -- 'audio' | 'video'
    duration_ms INTEGER NOT NULL DEFAULT 0, -- 原声总时长（毫秒）
    status TEXT NOT NULL DEFAULT 'draft',   -- 'draft' | 'practicing' | 'completed'
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- 2. 逻辑分段表 (segments)
CREATE TABLE IF NOT EXISTS segments (
    id TEXT PRIMARY KEY,                    -- UUID
    session_id TEXT NOT NULL,               -- 关联 sessions.id
    seq_index INTEGER NOT NULL,             -- 片段序号（从 1 开始递增）
    source_start_ms INTEGER NOT NULL,       -- 原文起始时间戳（毫秒）
    source_end_ms INTEGER NOT NULL,         -- 原文结束时间戳（毫秒）
    source_text TEXT DEFAULT '',            -- 原文 ASR 识别结果
    target_audio_path TEXT DEFAULT '',      -- 译员录音切片路径 (16kHz 单声道 WAV)
    target_duration_ms INTEGER DEFAULT 0,   -- 译员录音时长（毫秒）
    target_text TEXT DEFAULT '',            -- 译文 ASR 识别结果
    asr_status TEXT NOT NULL DEFAULT 'pending', -- 'pending' | 'processing' | 'done' | 'failed'
    ai_feedback_json TEXT DEFAULT '',       -- 大模型诊断结果 (JSON 格式)
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_segments_session_seq ON segments(session_id, seq_index);

-- 3. 大模型配置表 (llm_profiles)
CREATE TABLE IF NOT EXISTS llm_profiles (
    id TEXT PRIMARY KEY,                    -- UUID
    name TEXT NOT NULL,                     -- 配置名称（如 "DeepSeek 官方", "本地 Ollama"）
    protocol TEXT NOT NULL,                 -- 'openai' | 'anthropic' | 'gemini' | 'ollama'
    base_url TEXT NOT NULL,                 -- API 地址
    api_key TEXT DEFAULT '',                -- API Key（本地加密存储）
    model_name TEXT NOT NULL,               -- 模型标识（如 deepseek-chat, qwen2.5:14b）
    max_context_tokens INTEGER DEFAULT 8192,-- 最大上下文 Token 限制
    context_window_segments INTEGER DEFAULT 2, -- 滑动窗口：附带前 K 段原文作为上下文
    temperature REAL DEFAULT 0.2,           -- 采样温度
    max_output_tokens INTEGER DEFAULT 2048, -- 最大输出 Token
    is_default BOOLEAN DEFAULT 0,           -- 是否为默认配置
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- 4. 提示词模板表 (prompt_templates)
CREATE TABLE IF NOT EXISTS prompt_templates (
    id TEXT PRIMARY KEY,                    -- UUID
    name TEXT NOT NULL,                     -- 模板名称（如 "CATTI 二口标准", "外事严谨评估"）
    system_prompt TEXT NOT NULL,            -- System Prompt
    user_prompt_template TEXT NOT NULL,     -- 支持 {{source_text}}, {{target_text}}, {{context_history}}
    is_default BOOLEAN DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
```

---

## 2. Golang 核心数据结构 (`internal/model/models.go`)

```go
package model

import "time"

// Session 练习场次
type Session struct {
	ID         string    `json:"id" db:"id"`
	Title      string    `json:"title" db:"title"`
	MediaPath  string    `json:"mediaPath" db:"media_path"`
	MediaType  string    `json:"mediaType" db:"media_type"` // "audio" | "video"
	DurationMs int64     `json:"durationMs" db:"duration_ms"`
	Status     string    `json:"status" db:"status"`
	CreatedAt  time.Time `json:"createdAt" db:"created_at"`
	UpdatedAt  time.Time `json:"updatedAt" db:"updated_at"`
}

// Segment 逻辑分段（原文时间戳 + 译文独立录音切片）
type Segment struct {
	ID               string    `json:"id" db:"id"`
	SessionID        string    `json:"sessionId" db:"session_id"`
	SeqIndex         int       `json:"seqIndex" db:"seq_index"`
	SourceStartMs    int64     `json:"sourceStartMs" db:"source_start_ms"`
	SourceEndMs      int64     `json:"sourceEndMs" db:"source_end_ms"`
	SourceText       string    `json:"sourceText" db:"source_text"`
	TargetAudioPath  string    `json:"targetAudioPath" db:"target_audio_path"`
	TargetDurationMs int64     `json:"targetDurationMs" db:"target_duration_ms"`
	TargetText       string    `json:"targetText" db:"target_text"`
	ASRStatus        string    `json:"asrStatus" db:"asr_status"` // pending, processing, done, failed
	AIFeedbackJSON   string    `json:"aiFeedbackJson" db:"ai_feedback_json"`
	CreatedAt        time.Time `json:"createdAt" db:"created_at"`
}

// LLMProfile 自定义大模型配置
type LLMProfile struct {
	ID                    string  `json:"id" db:"id"`
	Name                  string  `json:"name" db:"name"`
	Protocol              string  `json:"protocol" db:"protocol"` // openai, anthropic, gemini, ollama
	BaseURL               string  `json:"baseUrl" db:"base_url"`
	APIKey                string  `json:"apiKey" db:"api_key"`
	ModelName             string  `json:"modelName" db:"model_name"`
	MaxContextTokens      int     `json:"maxContextTokens" db:"max_context_tokens"`
	ContextWindowSegments int     `json:"contextWindowSegments" db:"context_window_segments"`
	Temperature           float64 `json:"temperature" db:"temperature"`
	MaxOutputTokens       int     `json:"maxOutputTokens" db:"max_output_tokens"`
	IsDefault             bool    `json:"isDefault" db:"is_default"`
}

// PromptTemplate 提示词模板
type PromptTemplate struct {
	ID                 string `json:"id" db:"id"`
	Name               string `json:"name" db:"name"`
	SystemPrompt       string `json:"systemPrompt" db:"system_prompt"`
	UserPromptTemplate string `json:"userPromptTemplate" db:"user_prompt_template"`
	IsDefault          bool   `json:"isDefault" db:"is_default"`
}

// AIFeedback 结构化大模型诊断报告（序列化后存入 ai_feedback_json）
type AIFeedback struct {
	Score                int             `json:"score"`                // 综合评分 (0-100)
	Omissions            []FeedbackIssue `json:"omissions"`            // 漏译列表
	Mistranslations      []FeedbackIssue `json:"mistranslations"`      // 错译/偏差列表
	DeliverySuggestions  []string        `json:"deliverySuggestions"`  // 表达与流畅度建议
	ReferenceTranslation string          `json:"referenceTranslation"` // 参考译文
}

type FeedbackIssue struct {
	SourceSnippet string `json:"sourceSnippet"` // 原文对应片段
	TargetSnippet string `json:"targetSnippet"` // 译文对应片段（漏译时可为空）
	Explanation   string `json:"explanation"`   // 问题说明与修改建议
}

// ASRTask 异步语音识别队列任务
type ASRTask struct {
	SegmentID       string
	MediaPath       string
	SourceStartMs   int64
	SourceEndMs     int64
	TargetAudioPath string
}
```

---

## 3. 核心服务接口与 Wails IPC 边界

后端按领域拆分为 5 个核心 Service，并通过 Wails 绑定暴露给前端：

1. **SessionService**：创建/删除/查询练习场次；导入本地媒体文件并探测时长（via FFmpeg）。
2. **SegmentService**：保存人工切分点（Cue Points）；接收前端上传或后端录制的 16kHz WAV 切片；触发异步 `ASRTask` 入队。
3. **ASRWorkerPool**（后台 Goroutine 池）：
   * 消费 `ASRTask`：调用 FFmpeg 瞬时抽取 `[SourceStartMs, SourceEndMs]` 的 16kHz 临时 WAV。
   * 调用 `sherpa-onnx-go`（SenseVoice-Small）分别识别原文与译文。
   * 更新 SQLite 并通过 Wails `runtime.EventsEmit("asr:updated", segment)` 实时推送给前端。
4. **LLMService**：
   * 实现多协议适配器（OpenAI 兼容 / Anthropic / Gemini / Ollama）。
   * 按 `ContextWindowSegments` ($K$) 拼接前 $K$ 段原文，注入 `PromptTemplate`，校验 `MaxContextTokens` 后发起请求。
   * 强制要求返回符合 `AIFeedback` 结构的 JSON 并持久化。
5. **ExportService**：调用 FFmpeg 将某场次的所有 `target_audio_path` 无缝拼接为完整 MP3/WAV；导出 Markdown 复盘报告。