package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

func TestPreviewNamesOnly(t *testing.T) {
	tr := turn{language: locale("ru"), names: names{}}
	tr.names.index(map[string]any{"id": "opaque", "title": map[string]any{"text": "Цветы"}, "person_id": "other", "person_name": "Ирина"})
	args := map[string]any{"request_id": "opaque", "personIds": []any{"other"}, "operation_id": "secret"}
	body, ok := tr.describe("", args)
	if !ok || !strings.Contains(body, "Цветы") || !strings.Contains(body, "Ирина") || strings.Contains(body, "opaque") || strings.Contains(body, "other") || strings.Contains(body, "secret") {
		t.Fatal(body)
	}
	args["tagId"] = "unverified"
	if _, ok := tr.describe("", args); ok {
		t.Fatal("unknown id")
	}
}

type writingAPI struct {
	*fake
	list catalog.List
}

func (w writingAPI) List(context.Context, string) (catalog.List, error) { return w.list, nil }
func (w writingAPI) Ask(context.Context, []agent.Message, []string, string, func(context.Context, string, map[string]any) (json.RawMessage, error)) (agent.Reply, error) {
	return agent.Reply{Proposal: &agent.Proposal{Kind: "mcp", Tool: "tentura_profile_update", Args: map[string]any{"display_name": "Anna"}}}, nil
}

func (w writingAPI) Call(_ context.Context, _ string, tool string, _ map[string]any) (json.RawMessage, error) {
	w.calls = append(w.calls, tool)
	return nil, tentura.ErrUnauthorized
}

func TestOneShotWriteNoAuthRetry(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	list, err := catalog.New([]*catalog.Tool{{Name: "tentura_profile_update", Kind: "private", Title: "Change profile", Input: map[string]any{"type": "object"}}})
	if err != nil {
		t.Fatal(err)
	}
	w := writingAPI{f, list}
	a.api = w
	a.model = w
	f.send(a, 1, "Change name to Anna")
	yes := f.button(t)
	if len(f.calls) != 0 || !strings.Contains(f.text, "Anna") {
		t.Fatal(f.text, f.calls)
	}
	f.send(a, 1, yes)
	if !strings.Contains(f.text, "/disconnect") || !strings.Contains(f.text, "/connect") {
		t.Fatal(f.text)
	}
	f.send(a, 1, yes)
	if len(f.calls) != 1 || f.refreshes != 0 {
		t.Fatal(f.calls, f.refreshes)
	}
	f.send(a, 1, "Change name to Anna")
	yes = f.button(t)
	list["tentura_profile_update"].Annotations.Destructive = true
	f.send(a, 1, yes)
	if len(f.calls) != 1 {
		t.Fatal("grant changed")
	}
}

// Append is marked destructive by the server because it can set the cover, and
// runs only after approval; an unusable stage or append still blocks uploads.
func TestPhotoStagingGuard(t *testing.T) {
	tr := turn{list: catalog.List{"tentura_request_media_stage": {Kind: "private"}, "tentura_request_media_append": {Kind: "destructive"}}}
	tr.list["tentura_request_media_append"].Annotations.Destructive = true
	if !tr.photosAllowed() {
		t.Fatal("append with approval refused")
	}
	tr.list["tentura_request_media_stage"].Annotations.Destructive = true
	if tr.photosAllowed() {
		t.Fatal("would upload through a destructive stage")
	}
	delete(tr.list, "tentura_request_media_append")
	tr.list["tentura_request_media_stage"].Annotations.Destructive = false
	if tr.photosAllowed() {
		t.Fatal("would upload without append")
	}
}

func TestShareRecipientsAndOptions(t *testing.T) {
	tr := turn{language: locale("ru"), names: names{"opaque": "Анна"}}
	if _, ok := tr.describe("recipients", []any{"opaque", "unknown"}); ok {
		t.Fatal("unverified recipient")
	}
	preview, ok := tr.describe("", map[string]any{"recipients": []any{"opaque"}, "action": "poll_vote", "title": "poll_vote"})
	if !ok || !strings.Contains(preview, "Анна") || strings.Contains(preview, "opaque") || !strings.Contains(preview, "проголосовать") || strings.Count(preview, "poll_vote") != 1 {
		t.Fatal(preview)
	}
}
