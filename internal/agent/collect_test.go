package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCollectPagesReadsTheWholeList(t *testing.T) {
	read := func(_ context.Context, _ string, args map[string]any) (json.RawMessage, error) {
		n := 0
		if c, ok := args["cursor"].(string); ok {
			fmt.Sscanf(c, "p%d", &n)
		}
		next := ""
		if n < 3 {
			next = fmt.Sprintf(`,"nextCursor":"p%d"`, n+1)
		}
		return json.RawMessage(fmt.Sprintf(`{"people":[%d,%d]%s}`, n*2, n*2+1, next)), nil
	}
	d := decision{readName: "tentura_people_list", args: map[string]any{"limit": 2}, pageable: true}
	first, _ := read(context.Background(), d.readName, d.args)
	got := string(collectPages(context.Background(), d, first, read))
	if got != `{"people":[0,1,2,3,4,5,6,7]}` {
		t.Fatal(got)
	}
}

func TestLoadingABuiltInNameKeepsTheSelection(t *testing.T) {
	s := &selection{loaded: []string{"tentura_inbox"}}
	d, err := s.gate("load_tools", map[string]any{"names": []any{"append_photos"}})
	if err != nil || len(d.selected) != 1 || d.selected[0] != "tentura_inbox" {
		t.Fatal(d, err)
	}
}

func TestReadReuseAcrossPages(t *testing.T) {
	calls := 0
	read := oncePerRead(func(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
		calls++
		return json.RawMessage(`{"items":[2],"nextCursor":"loop"}`), nil
	})
	d := decision{readName: "tentura_people_list", args: map[string]any{"limit": 2}}
	got := collectPages(t.Context(), d, json.RawMessage(`{"items":[1],"nextCursor":"loop"}`), read)
	if string(got) != `{"items":[1,2],"nextCursor":"loop"}` {
		t.Fatal(string(got))
	}
	_, _ = read(t.Context(), d.readName, map[string]any{"cursor": "loop", "limit": float64(2)})
	_, _ = read(t.Context(), d.readName, map[string]any{"cursor": "other", "limit": 2})
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestChatDoesNotAttributeOfferNotesToChatAuthors(t *testing.T) {
	raw := json.RawMessage(`{"items":[{"event":{"payload":{"joinedUserId":"U1","offerNote":"secret note"}}},{"event":null,"body":{"text":"hi"}}]}`)
	got, _, err := toolEnvelope(decision{readName: "tentura_discussion_read"}, raw)
	if err != nil || strings.Contains(string(got), "secret note") || !strings.Contains(string(got), "hi") || !strings.Contains(string(got), "U1") {
		t.Fatal(string(got), err)
	}
}
