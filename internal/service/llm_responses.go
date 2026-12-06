package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"ci-trainer/internal/model"
)

const protocolOpenAIResponses = "openai_responses"

var errResponsesOutputLimit = errors.New("模型输出达到 Token 上限。请增加最大输出 Token 后重试")

type openAIResponsesReply struct {
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Status  string `json:"status"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	OutputText string `json:"output_text"`
}

func (s *LLMService) generateResponses(ctx context.Context, endpoint *url.URL, p model.LLMProfile, system, user string, structured bool) (string, error) {
	body := map[string]any{
		"model": p.ModelName, "instructions": system, "input": user,
		"max_output_tokens": p.MaxOutputTokens, "temperature": p.Temperature, "store": false,
	}
	if structured {
		body["text"] = map[string]any{"format": map[string]string{"type": "json_object"}}
	}
	var reply openAIResponsesReply
	err := s.request(ctx, http.MethodPost, endpoint, protocolOpenAIResponses, p.APIKey, body, &reply)
	var rejected *llmHTTPError
	if errors.As(err, &rejected) && rejected.status == http.StatusBadRequest && rejected.param == "temperature" &&
		(rejected.code == "unsupported_parameter" || rejected.code == "unsupported_value") {
		// Some reasoning models only accept their default sampling settings.
		delete(body, "temperature")
		err = s.request(ctx, http.MethodPost, endpoint, protocolOpenAIResponses, p.APIKey, body, &reply)
	}
	if err != nil {
		return "", err
	}
	return reply.text(p.APIKey)
}

func (r openAIResponsesReply) text(key string) (string, error) {
	if r.Error != nil {
		if detail := strings.TrimSpace(llmErrorDetail(r.Error.Message, key)); detail != "" {
			return "", fmt.Errorf("模型生成响应失败：%s", detail)
		}
		return "", errors.New("模型生成响应失败，请检查模型配置")
	}
	var output strings.Builder
	var incompleteMessage bool
	for _, item := range r.Output {
		if item.Type != "message" || item.Role != "assistant" {
			continue
		}
		incompleteMessage = incompleteMessage || (item.Status != "" && item.Status != "completed")
		for _, content := range item.Content {
			switch content.Type {
			case "refusal":
				return "", errors.New("模型拒绝了请求")
			case "output_text":
				output.WriteString(content.Text)
			}
		}
	}
	reason := r.IncompleteDetails.Reason
	if r.Status == "incomplete" || reason != "" {
		switch reason {
		case "max_output_tokens":
			return "", errResponsesOutputLimit
		case "content_filter":
			return "", errors.New("模型响应被内容过滤中止")
		case "":
			return "", errors.New("模型返回的响应不完整，请重试")
		default:
			return "", fmt.Errorf("模型返回的响应不完整（%s）", llmErrorDetail(reason, key))
		}
	}
	if r.Status != "" && r.Status != "completed" {
		return "", fmt.Errorf("模型未完成响应（%s）", llmErrorDetail(r.Status, key))
	}
	if incompleteMessage {
		return "", errors.New("模型返回的响应不完整，请重试")
	}
	if text := strings.TrimSpace(output.String()); text != "" {
		return text, nil
	}
	if text := strings.TrimSpace(r.OutputText); text != "" {
		return text, nil
	}
	return "", errors.New("模型未返回可用文本，请检查模型名称和接口协议")
}
