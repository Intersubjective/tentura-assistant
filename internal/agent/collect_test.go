package agent

import (
	"context"
	"encoding/json"
	"fmt"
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
