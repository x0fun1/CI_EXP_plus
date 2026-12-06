package service

import (
	"fmt"
	"strings"
	"testing"

	"ci-trainer/internal/model"
)

func BenchmarkAuditPromptHistory(b *testing.B) {
	profile := model.LLMProfile{MaxContextTokens: 8192, MaxOutputTokens: 1024}
	template := model.PromptTemplate{
		SystemPrompt:       "Evaluate an interpreter using this context: {{context_history}}",
		UserPromptTemplate: "前文：{{context_history}}\n原文：{{source_text}}\n译文：{{target_text}}",
	}
	segment := model.Segment{SourceText: strings.Repeat("A short source transcript. ", 10), TargetText: strings.Repeat("一段对应的译文。", 10)}
	history := make([]string, 192)
	for i := range history {
		history[i] = fmt.Sprintf("第 %d 段：This paragraph contains details relevant to the translation.", i+1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, _, err := buildPrompt(profile, template, segment, history); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAuditPromptRejectExpansion(b *testing.B) {
	profile := model.LLMProfile{MaxContextTokens: 4096, MaxOutputTokens: 1024}
	template := model.PromptTemplate{UserPromptTemplate: strings.Repeat("{{source_text}}\n", 32)}
	segment := model.Segment{SourceText: strings.Repeat("x", 16<<10)}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, _, err := buildPrompt(profile, template, segment, nil); err == nil {
			b.Fatal("oversized input was accepted")
		}
	}
}
