package service

import (
	"database/sql"
	"errors"
	"math"
	"net/url"
	"strings"

	"ci-trainer/internal/db"
	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

type ConfigService struct{ w *Workspace }

func NewConfigService(w *Workspace) *ConfigService { return &ConfigService{w: w} }

func (s *ConfigService) ListLLMProfiles() ([]model.LLMProfile, error) {
	rows, err := s.w.db.QueryContext(s.w.ctx, `SELECT `+db.ProfileColumns+` FROM llm_profiles ORDER BY is_default DESC, created_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	profiles := []model.LLMProfile{}
	for rows.Next() {
		profile, err := db.ScanProfile(rows)
		if err != nil {
			return nil, err
		}
		profile.APIKey = ""
		profiles = append(profiles, profile)
	}
	return profiles, rows.Err()
}

func (s *ConfigService) GetLLMProfile(id string) (model.LLMProfile, error) {
	p, err := db.ScanProfile(s.w.db.QueryRowContext(s.w.ctx, `SELECT `+db.ProfileColumns+` FROM llm_profiles WHERE id=?`, id))
	if err != nil {
		return p, missing(err, "模型配置")
	}
	p.APIKey, err = s.w.readKey(p.APIKey)
	return p, err
}

func normalizeProfile(p *model.LLMProfile) error {
	p.Name = strings.TrimSpace(p.Name)
	p.Protocol = strings.ToLower(strings.TrimSpace(p.Protocol))
	p.ModelName = strings.TrimSpace(p.ModelName)
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	p.APIKey = strings.TrimSpace(p.APIKey)
	switch p.Protocol {
	case "openai", protocolOpenAIResponses, "anthropic", "gemini", "ollama":
	default:
		return errors.New("请选择支持的模型协议")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" {
		return errors.New("模型地址必须是有效的 HTTP 或 HTTPS URL")
	}
	if p.MaxContextTokens < 1 || p.MaxOutputTokens < 1 || p.MaxOutputTokens >= p.MaxContextTokens {
		return errors.New("最大输出 Token 必须大于 0，且小于最大上下文 Token")
	}
	if p.ContextWindowSegments < 0 || math.IsNaN(p.Temperature) || p.Temperature < 0 || p.Temperature > 2 {
		return errors.New("滑动窗口段数不能为负，Temperature 必须在 0 至 2 之间")
	}
	if strings.ContainsAny(p.APIKey, "\r\n") {
		return errors.New("API Key 不能包含换行")
	}
	return nil
}

func (s *ConfigService) SaveLLMProfile(p model.LLMProfile) (model.LLMProfile, error) {
	if err := normalizeProfile(&p); err != nil {
		return p, err
	}
	if p.Name == "" || p.ModelName == "" {
		return p, errors.New("请填写配置名称和模型名称")
	}
	key, err := s.w.storeKey(p.APIKey)
	if err != nil {
		return p, err
	}
	tx, err := s.w.db.BeginTx(s.w.ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if p.IsDefault {
		if _, err := tx.ExecContext(s.w.ctx, `UPDATE llm_profiles SET is_default=0 WHERE is_default=1`); err != nil {
			return p, err
		}
	}
	args := []any{p.Name, p.Protocol, p.BaseURL, key, p.ModelName, p.MaxContextTokens, p.ContextWindowSegments, p.Temperature, p.MaxOutputTokens, p.IsDefault}
	if p.ID == "" {
		p.ID = uuid.NewString()
		_, err = tx.ExecContext(s.w.ctx, `INSERT INTO llm_profiles
			(name,protocol,base_url,api_key,model_name,max_context_tokens,context_window_segments,temperature,max_output_tokens,is_default,id)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`, append(args, p.ID)...)
	} else {
		var result sql.Result
		result, err = tx.ExecContext(s.w.ctx, `UPDATE llm_profiles SET
			name=?,protocol=?,base_url=?,api_key=?,model_name=?,max_context_tokens=?,context_window_segments=?,temperature=?,max_output_tokens=?,is_default=?
			WHERE id=?`, append(args, p.ID)...)
		err = changed(result, err, "模型配置")
	}
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func (s *ConfigService) DeleteLLMProfile(id string) error {
	result, err := s.w.db.ExecContext(s.w.ctx, `DELETE FROM llm_profiles WHERE id=?`, id)
	return changed(result, err, "模型配置")
}

func (s *ConfigService) ListPromptTemplates() ([]model.PromptTemplate, error) {
	rows, err := s.w.db.QueryContext(s.w.ctx, `SELECT `+db.TemplateColumns+` FROM prompt_templates ORDER BY is_default DESC, created_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	templates := []model.PromptTemplate{}
	for rows.Next() {
		t, err := db.ScanTemplate(rows)
		if err != nil {
			return nil, err
		}
		templates = append(templates, t)
	}
	return templates, rows.Err()
}

func (s *ConfigService) GetPromptTemplate(id string) (model.PromptTemplate, error) {
	t, err := db.ScanTemplate(s.w.db.QueryRowContext(s.w.ctx, `SELECT `+db.TemplateColumns+` FROM prompt_templates WHERE id=?`, id))
	return t, missing(err, "提示词模板")
}

func (s *ConfigService) SavePromptTemplate(t model.PromptTemplate) (model.PromptTemplate, error) {
	t.Name = strings.TrimSpace(t.Name)
	t.SystemPrompt = strings.TrimSpace(t.SystemPrompt)
	t.UserPromptTemplate = strings.TrimSpace(t.UserPromptTemplate)
	if t.Name == "" || t.SystemPrompt == "" || t.UserPromptTemplate == "" {
		return t, errors.New("请填写模板名称、System Prompt 和 User Prompt")
	}
	for _, variable := range []string{"{{source_text}}", "{{target_text}}"} {
		if !strings.Contains(t.UserPromptTemplate, variable) && !strings.Contains(t.SystemPrompt, variable) {
			return t, errors.New("提示词须包含 " + variable)
		}
	}
	tx, err := s.w.db.BeginTx(s.w.ctx, nil)
	if err != nil {
		return t, err
	}
	defer tx.Rollback()
	if t.IsDefault {
		if _, err := tx.ExecContext(s.w.ctx, `UPDATE prompt_templates SET is_default=0 WHERE is_default=1`); err != nil {
			return t, err
		}
	}
	if t.ID == "" {
		t.ID = uuid.NewString()
		_, err = tx.ExecContext(s.w.ctx, `INSERT INTO prompt_templates
			(id,name,system_prompt,user_prompt_template,is_default) VALUES (?,?,?,?,?)`, t.ID, t.Name, t.SystemPrompt, t.UserPromptTemplate, t.IsDefault)
	} else {
		var result sql.Result
		result, err = tx.ExecContext(s.w.ctx, `UPDATE prompt_templates SET name=?,system_prompt=?,user_prompt_template=?,is_default=? WHERE id=?`,
			t.Name, t.SystemPrompt, t.UserPromptTemplate, t.IsDefault, t.ID)
		err = changed(result, err, "提示词模板")
	}
	if err != nil {
		return t, err
	}
	return t, tx.Commit()
}

func (s *ConfigService) DeletePromptTemplate(id string) error {
	result, err := s.w.db.ExecContext(s.w.ctx, `DELETE FROM prompt_templates WHERE id=?`, id)
	return changed(result, err, "提示词模板")
}
