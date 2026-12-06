package service

import (
	"encoding/json"
	"testing"

	"ci-trainer/internal/model"
)

func TestPromptBudgetRejectsInvalidUTF8BeforeJSONExpansion(t *testing.T) {
	segment := model.Segment{SourceText: "转写\xff"}
	template := model.PromptTemplate{UserPromptTemplate: "{{source_text}}"}
	const reserve = 16
	profile := model.LLMProfile{
		MaxContextTokens: inputBudget("\n\n"+feedbackInstruction, segment.SourceText) + reserve,
		MaxOutputTokens:  reserve,
	}
	system, user, err := buildPrompt(profile, template, segment, nil)
	if err != nil {
		return
	}
	// The standard JSON encoder silently replaces each invalid byte with a
	// three-byte Unicode code point. Count the decoded prompt the model sees.
	type message struct{ System, User string }
	wire, err := json.Marshal(message{system, user})
	if err != nil {
		t.Fatal(err)
	}
	var decoded message
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	if got := inputBudget(decoded.System, decoded.User); got > profile.MaxContextTokens-reserve {
		t.Fatalf("JSON input uses %d budget units after encoding; available %d", got, profile.MaxContextTokens-reserve)
	}
}
