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

func TestRememberTypedReferences(t *testing.T) {
	tr := turn{}
	tr.indexResults("tentura_post_get", map[string]any{"post_id": "B1", "rootExcerpt": map[string]any{"text": "Книжный обмен"}})
	for i := range 40 {
		tr.reference("person", string(rune('A'+i)), "name", false)
	}
	if len(tr.Recent) != maxReferences || !tr.Recent[0].Last || tr.Recent[0].Label != "Книжный обмен" {
		t.Fatal(tr.Recent)
	}
	tr.reference("request", "B2", "Библиотека", false)
	tr.focusReply("", &agent.Proposal{RequestID: "B2"})
	if r := tr.Recent[len(tr.Recent)-1]; !r.Last || r.Kind != "request" || tr.Recent[0].Last {
		t.Fatal(tr.Recent)
	}
}
