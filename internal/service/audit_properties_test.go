package service

import (
	"bytes"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"ci-trainer/internal/model"
)

func TestQuickPromptRetainsNewestWholeHistoryWithinBudget(t *testing.T) {
	check := func(bits uint16, raw []byte, space uint16) bool {
		var history []string
		for i, n := range raw {
			text := "第 " + string(rune('A'+i%26)) + " 段："
			if n%6 == 0 {
				text = ""
			}
			history = append(history, strings.Repeat(text, int(n%13)))
		}
		segment := model.Segment{SourceText: "原文 {{target_text}}🗣", TargetText: "译文 & \"quote\"\n"}
		template := model.PromptTemplate{
			SystemPrompt:       "{{{source_text}} 按以下规则。" + strings.Repeat("<{{context_history}}>", int(bits%3)),
			UserPromptTemplate: "{{source_text}} / {{target_text}}" + strings.Repeat("\n{{context_history}}", int((bits>>2)%3)),
		}
		profile := model.LLMProfile{MaxContextTokens: 17 + int(space%4096), MaxOutputTokens: 16}
		gotSystem, gotUser, err := buildPrompt(profile, template, segment, history)
		var wantSystem, wantUser string
		var fits bool
		// Independent oracle: try complete rendered suffixes until one fits.
		for from := range len(history) + 1 {
			previous := strings.Join(history[from:], "\n")
			r := strings.NewReplacer("{{context_history}}", previous, "{{source_text}}", segment.SourceText, "{{target_text}}", segment.TargetText)
			wantSystem = r.Replace(template.SystemPrompt) + "\n\n" + feedbackInstruction
			wantUser = r.Replace(template.UserPromptTemplate)
			if previous != "" && !strings.Contains(template.SystemPrompt, "{{context_history}}") && !strings.Contains(template.UserPromptTemplate, "{{context_history}}") {
				wantUser += "\n\n前序原文（仅供理解语境）：\n" + previous
			}
			if len(wantSystem)+len(wantUser)+48+profile.MaxOutputTokens <= profile.MaxContextTokens {
				fits = true
				break
			}
		}
		return !fits && err != nil || fits && err == nil && gotSystem == wantSystem && gotUser == wantUser
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(17713))}); err != nil {
		t.Fatal(err)
	}
}

type auditHTTPTransport func(*http.Request) (*http.Response, error)

func (f auditHTTPTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type interruptedModelBody struct {
	prefix *bytes.Reader
	fail   func() error
}

func (body interruptedModelBody) Read(p []byte) (int, error) {
	n, err := body.prefix.Read(p)
	if err == io.EOF {
		return n, body.fail()
	}
	return n, err
}

func TestQuickInterruptedModelTransfersNeverPublish(t *testing.T) {
	payload := bytes.Repeat([]byte("diagnostic model fixture\n"), 1024)
	asset := asrTestArtifact("http://model.fixture/weights", "weights.gguf", payload)
	stable := asrPackage{ID: "audit-installed", Files: []asrDownloadFile{asset}, Required: []string{asset.Name}}
	other := asrPackage{ID: "audit-interrupted", Files: []asrDownloadFile{asset}, Required: []string{asset.Name}}
	manager := testASRManager(t, stable, other)
	root := filepath.Join(manager.w.root, "models")
	installed := filepath.Join(root, stable.ID)
	if err := os.Mkdir(installed, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, asset.Name), payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetActiveASRModel(stable.ID); err != nil {
		t.Fatal(err)
	}
	check := func(seed uint16) bool {
		offset := int(seed) % (len(payload) + 1)
		for _, cancel := range []bool{false, true} {
			manager.client = &http.Client{Transport: auditHTTPTransport(func(req *http.Request) (*http.Response, error) {
				body := interruptedModelBody{bytes.NewReader(payload[:offset]), func() error {
					if cancel {
						if err := manager.CancelASRModelDownload(other.ID); err != nil {
							return err
						}
						return req.Context().Err()
					}
					return io.ErrUnexpectedEOF
				}}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), ContentLength: int64(len(payload))}, nil
			})}
			if err := manager.DownloadAndEnableASRModel(other.ID, "default"); (!cancel && err == nil) || (cancel && err != nil) {
				t.Logf("offset %d, cancel %t: unexpected download result %v", offset, cancel, err)
				return false
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 || entries[0].Name() != stable.ID || manager.w.paths.ActiveASRModel() != stable.ID {
				t.Logf("offset %d, cancel %t: leftover or active selection changed: %v %v", offset, cancel, entries, err)
				return false
			}
			weights, err := os.ReadFile(filepath.Join(installed, asset.Name))
			if err != nil || !bytes.Equal(payload, weights) {
				return false
			}
		}
		return true
	}
	for _, offset := range []int{0, 1, len(payload) - 1, len(payload)} {
		if !check(uint16(offset)) {
			t.Fatalf("edge offset %d failed", offset)
		}
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 24, Rand: rand.New(rand.NewSource(41510))}); err != nil {
		t.Fatal(err)
	}
	_, release, err := manager.acquireActive()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := manager.DeleteASRModel(stable.ID); err == nil {
		t.Fatal("the pre-existing model can no longer be leased safely")
	}
}
