package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"net/http"
	"strings"
	"testing"
)

func TestSelectOnlyGrantedReads(t *testing.T) {
	var tools []*catalog.Tool
	if err := json.Unmarshal([]byte(`[
 {"name":"tentura_stats","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object","properties":{"size":{"type":"integer","maximum":4}},"required":["size"],"additionalProperties":false}},
 {"name":"tentura_delete","annotations":{"readOnlyHint":false},"inputSchema":{"type":"object"}}]`), &tools); err != nil {
		t.Fatal(err)
	}
	list, err := catalog.New(tools)
	if err != nil {
		t.Fatal(err)
	}
	steps := 0
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		q := readWire(t, r)
		raw, _ := json.Marshal(q.Tools)
		if strings.Contains(string(raw), "delete") || strings.Contains(string(raw), "tentura_stats") != (steps > 0) {
			t.Error(string(raw))
		}
		w.Header().Set("Content-Type", "application/json")
		steps++
		switch steps {
		case 1:
			fmt.Fprint(w, completion("", call("load_tools", `{"names":["stats"]}`)))
		case 2, 3:
			fmt.Fprint(w, completion("", call("tentura_stats", `{"size":3}`)))
		default:
			fmt.Fprint(w, completion("done"))
		}
	})
	ctx := WithCatalog(t.Context(), list)
	reads := 0
	_, err = a.Ask(ctx, nil, nil, "stats", func(_ context.Context, name string, args map[string]any) (json.RawMessage, error) {
		reads++
		if name != "tentura_stats" || args["size"] != float64(3) {
			t.Fatal(name, args)
		}
		return json.RawMessage(`{}`), nil
	})
	if err != nil || reads != 1 {
		t.Fatal(err, reads)
	}
	view := a.withCatalog(list)
	if _, err = view.gate("tentura_stats", `{"size":1}`); err == nil {
		t.Fatal("not selected")
	}
	view.selection.load([]string{"tentura_stats"})
	for _, raw := range []string{`{}`, `{"size":3,"user":1}`, `{"size":7}`, `{"size":"1"}`, `{"size":2,"size":3}`} {
		if _, err = view.gate("tentura_stats", raw); err == nil {
			t.Error(raw)
		}
	}
}

func TestFocusAndRecoverReadSchema(t *testing.T) {
	l := catalog.List{}
	for _, n := range []string{"request_search", "request_participants", "request_offers", "person_get", "request_plan", "discussion_read", "request_state", "facts_list"} {
		tool := &catalog.Tool{Name: "tentura_" + n}
		tool.Annotations.ReadOnly = true
		l[tool.Name] = tool
	}
	for q, name := range map[string]string{"Кто помогает?": "request_participants", "Прими отклик": "request_offers", "Покажи карточку Марии": "person_get", "Что за план?": "request_plan", "Что писали в чате?": "discussion_read", "Открой её статус": "request_state", "Какие факты?": "facts_list"} {
		s := selection{list: l}
		s.focus(q)
		if !contains(s.loaded, "tentura_"+name) || len(s.loaded) > 8 {
			t.Fatal(q, s.loaded)
		}
	}
	s := selection{list: l, loaded: []string{"tentura_request_participants"}}
	for _, name := range []string{"offer_accept", "unknown", "tentura_request_participants"} {
		if _, ok := s.recoverRead(name); ok {
			t.Fatal(name)
		}
	}
	d, ok := s.recoverRead("person_get")
	if !ok || d.readName != "" || d.proposal != nil || !contains(d.selected, "tentura_person_get") {
		t.Fatal(d)
	}
	if _, ok := s.recoverRead("person_get"); ok {
		t.Fatal("retried twice")
	}
}

func TestLoadedReadHonoursSmallerServerPage(t *testing.T) {
	var tools []*catalog.Tool
	if err := json.Unmarshal([]byte(`[{"name":"tentura_field_search","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object","properties":{"limit":{"type":"integer","maximum":20},"cursor":{"type":"string"}},"additionalProperties":false}}]`), &tools); err != nil {
		t.Fatal(err)
	}
	list, err := catalog.New(tools)
	if err != nil {
		t.Fatal(err)
	}
	s := selection{list: list, loaded: []string{"tentura_field_search"}}
	for _, name := range []string{"tentura_field_search", "tentura_tentura_field_search"} {
		d, err := s.gate(name, map[string]any{})
		if err != nil || d.readName != "tentura_field_search" || d.args["limit"] != 20 || !d.collect {
			t.Fatal(d, err)
		}
		for _, args := range []map[string]any{{"limit": 21}, {"cursor": "made-up"}} {
			if _, err := s.gate(name, args); err == nil {
				t.Fatal(args)
			}
		}
	}
}
