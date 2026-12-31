package app

import (
	"strings"
	"testing"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
)

func TestHistoryKeepsProposedAndDoneSteps(t *testing.T) {
	var tr turn
	tr.startTask("создай запрос и добавь фото", agent.Proposal{Kind: "draft_request", Title: "test"})
	if tr.Task == "" || len(tr.History) != 2 || !strings.Contains(tr.History[1].Content, "test") {
		t.Fatal(tr.Task, tr.History)
	}
	for range 20 {
		tr.remember("a", "b")
	}
	if len(tr.History) != 16 {
		t.Fatal(len(tr.History))
	}
}
