package catalog

import "testing"

func TestReviewedActions(t *testing.T) {
	for _, name := range []string{"post_close", "request_delete", "block", "request_withdraw", "unknown", "discussion_leave", "post_remove", "admission_revoke", "questions_ban"} {
		if (&Tool{Name: "tentura_" + name, Kind: "private"}).Write() {
			t.Fatal(name)
		}
	}
	for _, bad := range []map[string]any{{"action": "baton_cancel"}, {"close_post": true}, {"ops": []any{map[string]any{"op": "remove"}}}, {"outcome": "clear"}} {
		if safe(bad) {
			t.Fatal(bad)
		}
	}
	x := &Tool{Name: "tentura_profile_update", Kind: "private", Input: map[string]any{"type": "object", "required": []any{"operation_id", "display_name"}, "properties": map[string]any{"operation_id": map[string]any{"type": "string"}, "display_name": map[string]any{"type": "string"}}, "additionalProperties": false}}
	if _, err := New([]*Tool{x}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []map[string]any{{}, {"display_name": "Jane", "confirm": true}, {"display_name": "Jane", "operation_id": "replay"}, {"display_name": 42}, {"display_name": "Jane", "extra": "value"}} {
		if x.Prepare(v) {
			t.Fatal(v)
		}
	}
	args := map[string]any{"display_name": "Jane"}
	if !x.Prepare(args) || args["operation_id"] == nil {
		t.Fatal(args)
	}
	x.Annotations.Destructive = true
	if x.Allows(args) {
		t.Fatal("destructive action")
	}
}
