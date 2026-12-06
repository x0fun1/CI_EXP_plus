package service

import (
	"bytes"
	"ci-trainer/internal/model"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type llmMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type geminiPart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

func llmEndpoint(p model.LLMProfile, list bool) (*url.URL, string, error) {
	u, err := url.Parse(p.BaseURL)
	if err != nil {
		return nil, "", err
	}
	protocol := p.Protocol
	path := strings.TrimRight(u.Path, "/")
	if protocol == "ollama" && (strings.HasSuffix(path, "/v1") || strings.HasSuffix(path, "/chat/completions") || strings.HasSuffix(path, "/v1/models")) {
		protocol = "openai"
	}
	switch protocol {
	case "openai", protocolOpenAIResponses, "anthropic", "ollama":
		version, generate, models := "/v1", "/chat/completions", "/models"
		if protocol == protocolOpenAIResponses {
			generate = "/responses"
		} else if protocol == "anthropic" {
			generate = "/messages"
		} else if protocol == "ollama" {
			version, generate, models = "/api", "/chat", "/tags"
		}
		bare := path == ""
		base, isGenerate := strings.CutSuffix(path, generate)
		if !isGenerate {
			var isModels bool
			base, isModels = strings.CutSuffix(path, models)
			if !isModels && protocol == protocolOpenAIResponses {
				base, _ = strings.CutSuffix(path, "/chat/completions")
			}
		}
		if bare {
			base = version
		}
		if list {
			u.Path = base + models
		} else {
			u.Path = base + generate
		}
	case "gemini":
		base, _, found := strings.Cut(path, "/models/")
		if !found {
			base, _ = strings.CutSuffix(path, "/models")
		}
		if base == "" {
			base = "/v1beta"
		}
		u.Path = base + "/models"
		if !list {
			name, _ := strings.CutPrefix(p.ModelName, "models/")
			if name == "" || strings.ContainsAny(name, "/\\:?#%") {
				return nil, "", errors.New("模型名称应使用 Gemini 的 gemini-… 或 models/gemini-… 格式")
			}
			u.Path += "/" + name + ":generateContent"
		}
	}
	u.RawPath = ""
	return u, protocol, nil
}

func (s *LLMService) generate(ctx context.Context, p model.LLMProfile, system, user string, structured bool) (string, error) {
	endpoint, protocol, err := llmEndpoint(p, false)
	if err != nil {
		return "", err
	}
	if protocol == protocolOpenAIResponses {
		return s.generateResponses(ctx, endpoint, p, system, user, structured)
	}
	messages := []llmMessage{{Role: "system", Content: system}, {Role: "user", Content: user}}
	body := map[string]any{"model": p.ModelName, "temperature": p.Temperature, "max_tokens": p.MaxOutputTokens}
	switch protocol {
	case "openai":
		body["messages"] = messages
		body["stream"] = false
		// Reasoning model families on the official schema use a different output limit field.
		if strings.EqualFold(endpoint.Hostname(), "api.openai.com") &&
			(strings.HasPrefix(p.ModelName, "gpt-5") || strings.HasPrefix(p.ModelName, "o1") || strings.HasPrefix(p.ModelName, "o3") || strings.HasPrefix(p.ModelName, "o4")) {
			delete(body, "max_tokens")
			body["max_completion_tokens"] = p.MaxOutputTokens
		}
	case "anthropic":
		body["system"] = system
		body["messages"] = messages[1:]
	case "gemini":
		generation := map[string]any{"temperature": p.Temperature, "maxOutputTokens": p.MaxOutputTokens}
		if structured {
			generation["responseMimeType"] = "application/json"
		}
		body = map[string]any{
			"systemInstruction": geminiContent{Parts: []geminiPart{{Text: system}}},
			"contents":          []geminiContent{{Role: "user", Parts: []geminiPart{{Text: user}}}},
			"generationConfig":  generation,
		}
	case "ollama":
		body = map[string]any{"model": p.ModelName, "messages": messages, "stream": false,
			"options": map[string]any{"temperature": p.Temperature, "num_ctx": p.MaxContextTokens, "num_predict": p.MaxOutputTokens}}
		if structured {
			body["format"] = "json"
		}
	}
	var reply struct {
		Choices []struct {
			Message      llmMessage `json:"message"`
			FinishReason string     `json:"finish_reason"`
		} `json:"choices"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Candidates []struct {
			Content      geminiContent `json:"content"`
			FinishReason string        `json:"finishReason"`
		} `json:"candidates"`
		Message        llmMessage `json:"message"`
		DoneReason     string     `json:"done_reason"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if err := s.request(ctx, http.MethodPost, endpoint, protocol, p.APIKey, body, &reply); err != nil {
		return "", err
	}
	var text, finish string
	switch protocol {
	case "openai":
		if len(reply.Choices) > 0 {
			text, finish = reply.Choices[0].Message.Content, reply.Choices[0].FinishReason
		}
	case "anthropic":
		var parts []string
		for _, content := range reply.Content {
			if content.Type == "text" {
				parts = append(parts, content.Text)
			}
		}
		text, finish = strings.Join(parts, ""), reply.StopReason
	case "gemini":
		if reply.PromptFeedback.BlockReason != "" {
			return "", fmt.Errorf("请求被 Gemini 拒绝（%s）", reply.PromptFeedback.BlockReason)
		}
		if len(reply.Candidates) > 0 {
			var parts []string
			for _, part := range reply.Candidates[0].Content.Parts {
				if !part.Thought {
					parts = append(parts, part.Text)
				}
			}
			text, finish = strings.Join(parts, ""), reply.Candidates[0].FinishReason
		}
	case "ollama":
		text, finish = reply.Message.Content, reply.DoneReason
	}
	if structured && (finish == "length" || strings.EqualFold(finish, "max_tokens")) {
		return "", errors.New("模型输出达到 Token 上限。请增加最大输出 Token 后重试")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		if finish != "" {
			return "", fmt.Errorf("模型未返回可用文本（%s）", finish)
		}
		return "", errors.New("模型未返回可用文本，请检查模型名称和接口协议")
	}
	return text, nil
}

func (s *LLMService) ListModels(profile model.LLMProfile) ([]string, error) {
	if err := normalizeProfile(&profile); err != nil {
		return nil, err
	}
	endpoint, protocol, err := llmEndpoint(profile, true)
	if err != nil {
		return nil, err
	}
	names := []string{}
	params := endpoint.Query()
	if protocol == "gemini" {
		params.Set("pageSize", "1000")
	} else if protocol == "anthropic" {
		params.Set("limit", "1000")
	}
	for page := 0; page < 10; page++ {
		endpoint.RawQuery = params.Encode()
		var reply struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			Models []struct {
				Name     string   `json:"name"`
				Model    string   `json:"model"`
				Supports []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			NextPageToken string `json:"nextPageToken"`
			HasMore       bool   `json:"has_more"`
			LastID        string `json:"last_id"`
		}
		if err := s.request(s.w.ctx, http.MethodGet, endpoint, protocol, profile.APIKey, nil, &reply); err != nil {
			return nil, err
		}
		for _, row := range reply.Data {
			if row.ID != "" {
				names = append(names, row.ID)
			}
		}
		for _, row := range reply.Models {
			name := row.Name
			if name == "" {
				name = row.Model
			}
			if protocol == "gemini" {
				if !slices.Contains(row.Supports, "generateContent") {
					continue
				}
				name, _ = strings.CutPrefix(name, "models/")
			}
			if name != "" {
				names = append(names, name)
			}
		}
		if protocol == "gemini" && reply.NextPageToken != "" && reply.NextPageToken != params.Get("pageToken") {
			params.Set("pageToken", reply.NextPageToken)
		} else if protocol == "anthropic" && reply.HasMore && reply.LastID != "" && reply.LastID != params.Get("after_id") {
			params.Set("after_id", reply.LastID)
		} else {
			break
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

type llmHTTPError struct {
	status int
	code   string
	param  string
	detail string
}

func (e *llmHTTPError) Error() string {
	return fmt.Sprintf("模型接口返回 HTTP %d：%s", e.status, e.detail)
}

func (s *LLMService) request(ctx context.Context, method string, endpoint *url.URL, protocol, key string, payload any, dest any) error {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return errors.New("无法构建模型接口请求，请检查 Base URL")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if protocol == "anthropic" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if key != "" {
		switch protocol {
		case "anthropic":
			req.Header.Set("x-api-key", key)
		case "gemini":
			req.Header.Set("x-goog-api-key", key)
		default:
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		var networkError *url.Error
		if errors.As(err, &networkError) {
			err = networkError.Err
		}
		return fmt.Errorf("无法连接模型接口: %s", redact(err.Error(), key))
	}
	defer resp.Body.Close()
	const responseLimit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return fmt.Errorf("读取模型响应失败: %s", redact(err.Error(), key))
	}
	if len(data) > responseLimit {
		return errors.New("模型响应超过 4 MiB，请降低输出 Token 上限")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		failure := &llmHTTPError{status: resp.StatusCode}
		var envelope struct {
			Error json.RawMessage `json:"error"`
		}
		var detail string
		if json.Unmarshal(data, &envelope) == nil {
			var responseError struct {
				Message string          `json:"message"`
				Code    json.RawMessage `json:"code"`
				Param   json.RawMessage `json:"param"`
			}
			if json.Unmarshal(envelope.Error, &responseError) == nil {
				detail = responseError.Message
				_ = json.Unmarshal(responseError.Code, &failure.code)
				_ = json.Unmarshal(responseError.Param, &failure.param)
			} else {
				_ = json.Unmarshal(envelope.Error, &detail)
			}
		}
		failure.detail = llmErrorDetail(detail, key)
		if failure.detail == "" {
			failure.detail = http.StatusText(resp.StatusCode)
		}
		return failure
	}
	if err := json.Unmarshal(data, dest); err != nil {
		return errors.New("模型接口返回了无法解析的 JSON，请确认 Base URL 与协议匹配")
	}
	return nil
}

func llmErrorDetail(detail, key string) string {
	detail = redact(detail, key)
	if text := []rune(strings.TrimSpace(detail)); len(text) > 300 {
		return string(text[:300]) + "…"
	}
	return detail
}

func redact(text, key string) string {
	if key != "" {
		return strings.ReplaceAll(text, key, "[API Key]")
	}
	return text
}
