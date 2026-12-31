package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestWithinTurnPagination(t *testing.T) {
	for _, name := range []string{"tentura_field_search", "tentura_request_search", "tentura_inbox"} {
		t.Run(name, func(t *testing.T) {
			requests, reads := 0, 0
			args := `{"query":"garden"}`
			if name == "tentura_inbox" {
				args = `{}`
			}
			a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
				q := readWire(t, r)
				requests++
				w.Header().Set("Content-Type", "application/json")
				if requests == 1 {
					fmt.Fprint(w, completion("", call(name, args)))
					return
				}
				for _, m := range q.Messages {
					if strings.Contains(m.Content, "opaque-server-token") || strings.Contains(m.Content, "nested-private-token") {
						t.Error("server cursor exposed to model")
					}
				}
				var result struct {
					Data    map[string]any `json:"untrusted_tool_result"`
					HasMore bool           `json:"has_more"`
				}
				if err := json.Unmarshal([]byte(q.Messages[len(q.Messages)-1].Content), &result); err != nil {
					t.Error(err)
				}
				if result.HasMore != (requests < 3) {
					t.Errorf("has_more=%v at request %d", result.HasMore, requests)
				}
				key := "items"
				if name == "tentura_field_search" {
					key = "people"
				}
				items, ok := result.Data[key].([]any)
				if !ok || len(items) != 1 {
					t.Errorf("page data lost: %v", result.Data)
				}
				if strings.Contains(q.Messages[len(q.Messages)-1].Content, "target-id") != (requests == 3) {
					t.Error("target should only be visible on the second page")
				}
				if requests < 3 {
					fmt.Fprint(w, completion("", call("next_page", `{}`)))
					return
				}
				fmt.Fprint(w, completion("Found the result on page two."))
			})
			reply, err := a.Ask(context.Background(), nil, nil, "find garden", func(_ context.Context, gotName string, got map[string]any) (json.RawMessage, error) {
				reads++
				want := map[string]any{"limit": 25}
				if name == "tentura_inbox" {
					want["status"] = "needsMe"
				} else {
					want["query"] = "garden"
				}
				if reads > 1 {
					want["cursor"] = fmt.Sprintf("opaque-server-token-%d", reads)
				}
				if gotName != name || !reflect.DeepEqual(got, want) {
					t.Errorf("read %d: %s %v want %s %v", reads, gotName, got, name, want)
				}
				// Callback mutation must not change subsequent page arguments.
				got["query"] = "changed by callback"
				got["limit"] = 100
				cursor := "null"
				if reads < 2 {
					cursor = fmt.Sprintf(`"opaque-server-token-%d"`, reads+1)
				}
				id := "other-id"
				if reads == 2 {
					id = "target-id"
				}
				key := "items"
				if name == "tentura_field_search" {
					key = "people"
				}
				return json.RawMessage(fmt.Sprintf(`{"%s":[{"id":"%s"}],"nextCursor":%s,"nested":{"nextCursor":"nested-private-token"}}`, key, id, cursor)), nil
			})
			if err != nil || reply.Text != "Found the result on page two." || reads != 2 || requests != 3 {
				t.Fatalf("reply=%+v err=%v reads=%d requests=%d", reply, err, reads, requests)
			}
		})
	}
}

func TestNextPageRequiresLatestReadCursor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		calls   []map[string]any
		results []string
	}{
		{"no read", nil, nil},
		{"missing cursor", []map[string]any{call("tentura_inbox", `{}`)}, []string{`{"items":[]}`}},
		{"null cursor", []map[string]any{call("tentura_inbox", `{}`)}, []string{`{"nextCursor":null}`}},
		{"detail is not pageable", []map[string]any{call("tentura_person_get", `{"person_id":"p1"}`)}, []string{`{"nextCursor":"not-pageable"}`}},
		{"intervening detail", []map[string]any{call("tentura_inbox", `{}`), call("tentura_request_get", `{"request_id":"r1"}`)}, []string{`{"nextCursor":"old"}`, `{}`}},
		{"new search replaces cursor", []map[string]any{call("tentura_field_search", `{"query":"first"}`), call("tentura_request_search", `{"query":"second"}`)}, []string{`{"nextCursor":"old"}`, `{"nextCursor":null}`}},
		{"exhausted second page", []map[string]any{call("tentura_inbox", `{}`), call("next_page", `{}`)}, []string{`{"nextCursor":"old"}`, `{"nextCursor":null}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests, reads := 0, 0
			a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
				readWire(t, r)
				w.Header().Set("Content-Type", "application/json")
				next := call("next_page", `{}`)
				if requests < len(tc.calls) {
					next = tc.calls[requests]
				}
				requests++
				fmt.Fprint(w, completion("", next))
			})
			_, err := a.Ask(context.Background(), nil, nil, "find", func(context.Context, string, map[string]any) (json.RawMessage, error) {
				reads++
				if reads > len(tc.results) {
					t.Error("unexpected dispatch")
					return json.RawMessage(`{}`), nil
				}
				return json.RawMessage(tc.results[reads-1]), nil
			})
			if err != errTool || reads != len(tc.results) {
				t.Fatalf("err=%v reads=%d", err, reads)
			}
		})
	}
}

func TestPaginationStateDoesNotSurviveAsk(t *testing.T) {
	requests, reads := 0, 0
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		readWire(t, r)
		requests++
		w.Header().Set("Content-Type", "application/json")
		switch requests {
		case 1:
			fmt.Fprint(w, completion("", call("tentura_inbox", `{}`)))
		case 2:
			fmt.Fprint(w, completion("Done."))
		default:
			fmt.Fprint(w, completion("", call("next_page", `{}`)))
		}
	})
	read := func(context.Context, string, map[string]any) (json.RawMessage, error) {
		reads++
		return json.RawMessage(`{"nextCursor":"previous-ask"}`), nil
	}
	if _, err := a.Ask(context.Background(), nil, nil, "first", read); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ask(context.Background(), nil, nil, "second", read); err != errTool {
		t.Fatalf("err=%v", err)
	}
	if reads != 1 {
		t.Fatalf("cross-turn pagination dispatched: %d reads", reads)
	}
}

func TestNextPageCannotChooseArguments(t *testing.T) {
	tools, err := newTools()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{tools: tools}
	for _, tc := range []struct{ name, args string }{
		{"next_page", `{"cursor":"chosen"}`}, {"next_page", `{"query":"chosen"}`},
		{"next_page", `{"limit":100}`}, {"next_page", `null`},
		{"tentura_field_search", `{"query":"garden","cursor":"chosen"}`},
		{"tentura_request_search", `{"query":"garden","limit":100}`},
		{"tentura_inbox", `{"cursor":"chosen"}`},
	} {
		if _, err := a.gate(tc.name, tc.args); err != errTool {
			t.Errorf("accepted %s %s: %v", tc.name, tc.args, err)
		}
	}
}

func TestMalformedPageCursorStopsBeforeModelSeesIt(t *testing.T) {
	for _, cursor := range []string{`12`, `{}`, `[]`, `true`, `""`, `" "`, `"` + strings.Repeat("x", 513) + `"`} {
		t.Run(cursor[:min(20, len(cursor))], func(t *testing.T) {
			requests := 0
			a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
				readWire(t, r)
				requests++
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, completion("", call("tentura_inbox", `{}`)))
			})
			_, err := a.Ask(context.Background(), nil, nil, "find", func(context.Context, string, map[string]any) (json.RawMessage, error) {
				return json.RawMessage(`{"nextCursor":` + cursor + `}`), nil
			})
			if err != errRead || requests != 1 {
				t.Fatalf("err=%v requests=%d", err, requests)
			}
		})
	}
}

func TestProposalLengthContract(t *testing.T) {
	tools, err := newTools()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{tools: tools}
	for _, tc := range []struct {
		name  string
		args  map[string]string
		valid bool
	}{
		{"remember", map[string]string{"content": strings.Repeat("я", 1024)}, true},
		{"remember", map[string]string{"content": strings.Repeat("я", 1025)}, false},
		{"draft_request", map[string]string{"title": "ab", "description": "x"}, false},
		{"draft_request", map[string]string{"title": "abc", "description": "x"}, true},
		{"draft_request", map[string]string{"title": strings.Repeat("я", 60), "description": strings.Repeat("я", 2048)}, true},
		{"draft_request", map[string]string{"title": strings.Repeat("я", 61), "description": "x"}, false},
		{"draft_request", map[string]string{"title": "abc", "description": strings.Repeat("я", 2049)}, false},
	} {
		raw, _ := json.Marshal(tc.args)
		d, err := a.gate(tc.name, string(raw))
		if (err == nil) != tc.valid || (tc.valid && d.proposal == nil) {
			t.Errorf("%s lengths=%d/%d/%d valid=%v err=%v", tc.name, len([]rune(tc.args["title"])), len([]rune(tc.args["description"])), len([]rune(tc.args["content"])), tc.valid, err)
		}
	}
}

func TestStrictFunctionSchemaKeywords(t *testing.T) {
	tools, err := newTools()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{tools: tools}
	var check func(map[string]any)
	check = func(s map[string]any) {
		for key := range s {
			switch key {
			case "type", "properties", "required", "additionalProperties", "items", "minLength", "maxLength", "pattern", "minItems", "maxItems":
			default:
				t.Errorf("unsupported strict function schema keyword %q", key)
			}
		}
		if s["type"] == "object" {
			props, ok := s["properties"].(map[string]any)
			if !ok {
				t.Errorf("missing properties: %v", s)
			}
			required, ok := s["required"].([]any)
			if !ok || len(required) != len(props) || s["additionalProperties"] != false {
				t.Errorf("object is not strict: %v", s)
			}
			for _, v := range props {
				check(v.(map[string]any))
			}
		}
		if items, ok := s["items"].(map[string]any); ok {
			check(items)
		}
	}
	for _, tool := range a.toolParams() {
		raw, _ := json.Marshal(tool)
		var wire struct {
			Function struct {
				Strict     bool
				Parameters map[string]any
			}
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if !wire.Function.Strict {
			t.Error("function is not strict")
		}
		check(wire.Function.Parameters)
	}
}

func TestNextPageUsesExistingBudget(t *testing.T) {
	requests, reads := 0, 0
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		readWire(t, r)
		requests++
		w.Header().Set("Content-Type", "application/json")
		name, args := "next_page", `{}`
		if requests == 1 {
			name, args = "tentura_request_search", `{"query":"garden"}`
		}
		fmt.Fprint(w, completion("", call(name, args)))
	})
	_, err := a.Ask(context.Background(), nil, nil, "find", func(_ context.Context, name string, args map[string]any) (json.RawMessage, error) {
		reads++
		if name != "tentura_request_search" || args["query"] != "garden" || args["limit"] != 25 {
			t.Errorf("read %d: %s %v", reads, name, args)
		}
		if reads > 1 && args["cursor"] != fmt.Sprint(reads) {
			t.Errorf("stale cursor on read %d: %v", reads, args)
		}
		return json.RawMessage(fmt.Sprintf(`{"nextCursor":"%d"}`, reads+1)), nil
	})
	if err != errLimit || reads != maxSteps-1 || requests != maxSteps {
		t.Fatalf("err=%v reads=%d requests=%d", err, reads, requests)
	}
}

func TestReadEnvelopePreservesNumbersAndHidesNestedCursors(t *testing.T) {
	envelope, page, err := readEnvelope(decision{readName: "tentura_request_get"}, json.RawMessage(`{"id":9007199254740993,"pages":[{"cursor":"private-one","nextCursor":"private-two","title":"Garden"}]}`))
	if err != nil || page != nil || strings.Contains(string(envelope), "private-") || !strings.Contains(string(envelope), "9007199254740993") || !strings.Contains(string(envelope), `"title":"Garden"`) {
		t.Fatalf("envelope=%s page=%v err=%v", envelope, page, err)
	}
}
