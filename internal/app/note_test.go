package app

import (
	"testing"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
)

func TestCopiedNotesAreRecognisedAndRemoved(t *testing.T) {
	note := proposedNote + "append_photos]"
	if !copiedNote(" "+note) || !copiedNote(doneNote+"x]") || copiedNote("Done: added") {
		t.Fatal("note detection")
	}
	clean := withoutNotes([]agent.Message{{Role: "user", Content: note}, {Role: "assistant", Content: note}, {Role: "assistant", Content: "ok"}})
	if len(clean) != 2 || clean[0].Role != "user" || clean[1].Content != "ok" {
		t.Fatalf("%+v", clean)
	}
}
