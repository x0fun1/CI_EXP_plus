package service

import (
	"ci-trainer/internal/db"
	"ci-trainer/internal/model"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProtocolAnalysisPersistsAlignedFeedback(t *testing.T) {
	w := testWorkspace(t, t.TempDir())
	ctx := w.ctx
	for _, session := range []string{"session", "other"} {
		if _, err := w.db.Exec(`INSERT INTO sessions (id,title,media_path,media_type) VALUES (?,'audio','path','audio')`, session); err != nil {
			t.Fatal(err)
		}
	}
	for index, row := range []struct{ id, session, text string }{
		{"one", "session", "old-source"}, {"two", "session", "recent-source"}, {"three", "session", "current-source"},
		{"later", "session", "future-source"}, {"mixed", "other", "other-session"},
	} {
		seq := index + 1
		if row.session == "other" {
			seq = 2
		}
		_, err := w.db.Exec(`INSERT INTO segments (id,session_id,seq_index,source_start_ms,source_end_ms,source_text,target_text,asr_status)
			VALUES (?,?,?,0,1,?,'translation','done')`, row.id, row.session, seq, row.text)
		if err != nil {
			t.Fatal(err)
		}
	}
	config := NewConfigService(w)
	templates, err := config.ListPromptTemplates()
	if err != nil {
		t.Fatal(err)
	}
	llm := NewLLMService(w)
	const feedback = `{"score":82,"omissions":[{"sourceSnippet":"missing","targetSnippet":"","explanation":"Restore the number."}],"mistranslations":[],"deliverySuggestions":["Use a shorter sentence."],"referenceTranslation":"Reference wording."}`
	for _, protocol := range []string{"openai", "openai_responses", "anthropic", "gemini", "ollama"} {
		t.Run(protocol, func(t *testing.T) {
			paths := map[string]string{"openai": "/v1/chat/completions", "openai_responses": "/gateway/v1/responses", "anthropic": "/v1/messages", "gemini": "/v1beta/models/test-model:generateContent", "ollama": "/api/chat"}
			modelPaths := map[string]string{"openai": "/v1/models", "openai_responses": "/gateway/v1/models", "anthropic": "/v1/models", "gemini": "/v1beta/models", "ollama": "/api/tags"}
			server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				if protocol == "anthropic" && (req.Header.Get("x-api-key") != "dev-key" || req.Header.Get("anthropic-version") != "2023-06-01") ||
					protocol == "gemini" && req.Header.Get("x-goog-api-key") != "dev-key" ||
					(protocol == "ollama" || protocol == "openai" || protocol == "openai_responses") && req.Header.Get("Authorization") != "Bearer dev-key" {
					t.Error("incorrect provider authentication headers")
				}
				if protocol == "openai_responses" && req.URL.Query().Get("route") != "openai" {
					t.Error("Responses gateway query was lost")
				}
				res.Header().Set("Content-Type", "application/json")
				if req.Method == http.MethodGet && req.URL.Path == modelPaths[protocol] {
					data := map[string]string{
						"openai": `{"data":[{"id":"test-model"}]}`, "openai_responses": `{"data":[{"id":"test-model"}]}`, "anthropic": `{"data":[{"id":"test-model"}]}`,
						"gemini": `{"models":[{"name":"models/test-model","supportedGenerationMethods":["generateContent"]}]}`, "ollama": `{"models":[{"name":"test-model"}]}`,
					}
					res.Write([]byte(data[protocol]))
					return
				}
				if req.Method != http.MethodPost || req.URL.Path != paths[protocol] {
					t.Errorf("unexpected provider request: %s %s", req.Method, req.URL.Path)
					http.NotFound(res, req)
					return
				}
				var body map[string]json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				data, _ := json.Marshal(body)
				encoded := string(data)
				if !strings.Contains(encoded, "recent-source") || !strings.Contains(encoded, "current-source") || !strings.Contains(encoded, "translation") ||
					strings.Contains(encoded, "old-source") || strings.Contains(encoded, "future-source") || strings.Contains(encoded, "other-session") {
					t.Error("the generation request received the wrong context")
				}
				var reply any
				switch protocol {
				case "openai", "anthropic":
					if string(body["temperature"]) != "0.23" || string(body["max_tokens"]) != "503" {
						t.Error("generation parameters were not sent")
					}
					if protocol == "openai" {
						reply = map[string]any{"choices": []any{map[string]any{"message": llmMessage{Role: "assistant", Content: feedback}}}}
					} else {
						reply = map[string]any{"content": []any{map[string]string{"type": "text", "text": feedback}}}
					}
				case "openai_responses":
					var text struct {
						Format struct{ Type string } `json:"format"`
					}
					if string(body["temperature"]) != "0.23" || string(body["max_output_tokens"]) != "503" || string(body["store"]) != "false" ||
						!strings.Contains(string(body["instructions"]), "Output only a JSON object") || !strings.Contains(string(body["input"]), "recent-source") ||
						body["messages"] != nil || body["max_tokens"] != nil || json.Unmarshal(body["text"], &text) != nil || text.Format.Type != "json_object" {
						t.Errorf("invalid Responses request: %s", encoded)
					}
					reply = map[string]any{"status": "completed", "output": []any{
						map[string]any{"type": "reasoning", "summary": []map[string]string{{"type": "summary_text", "text": "Not diagnostic output"}}},
						map[string]any{"type": "message", "role": "assistant", "content": []map[string]string{
							{"type": "output_text", "text": feedback[:90]}, {"type": "output_text", "text": feedback[90:]},
						}},
					}}
				case "gemini":
					if !strings.Contains(encoded, `"maxOutputTokens":503`) || !strings.Contains(encoded, `"temperature":0.23`) {
						t.Error("Gemini generation parameters were not sent")
					}
					reply = map[string]any{"candidates": []any{map[string]any{"content": geminiContent{Parts: []geminiPart{{Text: feedback}}}}}}
				case "ollama":
					if !strings.Contains(encoded, `"num_predict":503`) || !strings.Contains(encoded, `"num_ctx":8192`) || !strings.Contains(encoded, `"temperature":0.23`) {
						t.Error("Ollama generation parameters were not sent")
					}
					reply = map[string]any{"message": llmMessage{Role: "assistant", Content: feedback}, "done": true}
				}
				_ = json.NewEncoder(res).Encode(reply)
			}))
			defer server.Close()
			baseURL := server.URL
			if protocol == "openai_responses" {
				baseURL += paths[protocol] + "?route=openai"
			}
			profile, err := config.SaveLLMProfile(model.LLMProfile{Name: protocol, Protocol: protocol, ModelName: "test-model",
				BaseURL: baseURL, APIKey: "dev-key", MaxContextTokens: 8192, ContextWindowSegments: 1, Temperature: 0.23, MaxOutputTokens: 503})
			if err != nil {
				t.Fatal(err)
			}
			if names, err := llm.ListModels(profile); err != nil || len(names) != 1 || names[0] != profile.ModelName {
				t.Fatalf("model names: %v, %v", names, err)
			}
			segment, err := llm.AnalyzeSegment("three", profile.ID, templates[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			persisted, err := db.Segment(ctx, w.db, segment.ID)
			if err != nil || segment.AIFeedbackJSON != persisted.AIFeedbackJSON || !strings.Contains(persisted.AIFeedbackJSON, `"score":82`) {
				t.Fatalf("feedback was not persisted: %v", err)
			}
		})
	}
}

func TestOpenAIResponsesConnectionRetriesOnlyUnsupportedTemperature(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		provider  string
		wantCalls int32
		wantError string
	}{
		{"temperature", http.StatusBadRequest, `{"error":{"code":"unsupported_parameter","param":"temperature","message":"Unsupported parameter: 'temperature'"}}`, 2, ""},
		{"other parameter", http.StatusBadRequest, `{"error":{"code":"unsupported_parameter","param":"max_output_tokens","message":"Unsupported token limit"}}`, 1, "Unsupported token limit"},
		{"unauthorized", http.StatusUnauthorized, `{"error":{"code":"invalid_api_key","message":"Invalid key: responses-dev-key"}}`, 1, "HTTP 401"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost || req.URL.Path != "/v1/responses" {
					t.Errorf("unexpected probe request: %s %s", req.Method, req.URL.Path)
				}
				var body map[string]json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if calls.Add(1) == 1 {
					if string(body["temperature"]) != "0.2" || !strings.Contains(string(body["input"]), "Reply with OK") {
						t.Errorf("invalid initial probe: %v", body)
					}
					res.WriteHeader(tc.status)
					res.Write([]byte(tc.provider))
					return
				}
				if body["temperature"] != nil || body["max_output_tokens"] == nil {
					t.Errorf("invalid Responses retry: %v", body)
				}
				res.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`))
			}))
			defer server.Close()
			llm := NewLLMService(testWorkspace(t, t.TempDir()))
			value, err := llm.TestConnection(model.LLMProfile{Protocol: "openai_responses", BaseURL: server.URL, APIKey: "responses-dev-key",
				ModelName: "gpt-5-mini", Temperature: 0.2, MaxContextTokens: 8192, MaxOutputTokens: 1024})
			if tc.wantError == "" {
				if err != nil || value != "OK" {
					t.Fatalf("probe reply: %q, %v", value, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "responses-dev-key") {
				t.Fatalf("unexpected or unredacted probe error: %v", err)
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("probe requests: %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}

func TestOpenAIResponsesRejectsIncompleteDiagnosis(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		res.Write([]byte(`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"score\":82}"}]}]}`))
	}))
	defer server.Close()
	w := testWorkspace(t, t.TempDir())
	profile := model.LLMProfile{Protocol: "openai_responses", BaseURL: server.URL, ModelName: "test-model", MaxContextTokens: 8192, MaxOutputTokens: 16}
	llm := NewLLMService(w)
	text, err := llm.generate(w.ctx, profile, "Respond with JSON.", "Evaluate this segment.", true)
	if text != "" || err == nil || !strings.Contains(err.Error(), "Token 上限") {
		t.Fatalf("incomplete diagnosis: %q, %v", text, err)
	}
	if text, err := llm.TestConnection(profile); text != "" || err != nil {
		t.Fatalf("a token-limited probe reached the model but reported %q, %v", text, err)
	}
}

func TestBudgetKeepsNewestContextAndCurrentSegment(t *testing.T) {
	profile := model.LLMProfile{MaxContextTokens: 900, MaxOutputTokens: 100}
	template := model.PromptTemplate{SystemPrompt: "diagnose", UserPromptTemplate: "{{context_history}}\n{{source_text}}\n{{target_text}}"}
	segment := model.Segment{SourceText: "source {{target_text}}", TargetText: "translated"}
	system, user, err := buildPrompt(profile, template, segment, []string{strings.Repeat("old ", 300), "the recent context"})
	if err != nil || strings.Contains(user, "old ") || !strings.Contains(user, "the recent context") || !strings.Contains(user, segment.SourceText) || inputBudget(system, user) > 800 {
		t.Fatalf("context window: %s, %v", user, err)
	}
	segment.TargetText = strings.Repeat("long ", 300)
	if _, _, err := buildPrompt(profile, template, segment, nil); err == nil {
		t.Fatal("an over-budget current segment would have been sent")
	}
	if _, err := decodeFeedback(`{"score":101,"omissions":[],"mistranslations":[],"deliverySuggestions":[],"referenceTranslation":"ref"}`); err == nil {
		t.Fatal("invalid feedback score was accepted")
	}
}
