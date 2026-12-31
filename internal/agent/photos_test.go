package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestPhotoProposalCountAndCoverBounds(t *testing.T) {
	for count := 1; count <= 10; count++ {
		for cover := 0; cover <= count; cover++ {
			t.Run(fmt.Sprintf("count=%d/cover=%d", count, cover), func(t *testing.T) {
				requests := 0
				a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
					q := readWire(t, r)
					requests++
					if len(q.Tools) != 10 {
						t.Errorf("got %d tools, want 10", len(q.Tools))
					}
					var schema map[string]any
					for _, tool := range q.Tools {
						if tool.Function.Name == "append_photos" {
							schema = tool.Function.Parameters
						}
					}
					if schema == nil {
						t.Error("missing append_photos tool")
					} else {
						props, _ := schema["properties"].(map[string]any)
						coverSchema, _ := props["cover"].(map[string]any)
						if schema["additionalProperties"] != false || len(props) != 2 || !reflect.DeepEqual(schema["required"], []any{"request_id", "cover"}) || coverSchema["type"] != "integer" || coverSchema["minimum"] != float64(0) || coverSchema["maximum"] != float64(count) {
							t.Errorf("incorrect photo schema: %v", schema)
						}
					}
					prompt := q.Messages[0].Content
					for _, phrase := range []string{fmt.Sprintf("%d photos", count), "append_photos", "ambiguous", "read", "cannot see", "1-based", "0"} {
						if !strings.Contains(prompt, phrase) {
							t.Errorf("photo prompt missing %q", phrase)
						}
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, completion("Pending review.", call("append_photos", fmt.Sprintf(`{"request_id":"r1","cover":%d}`, cover))))
				})
				reply, err := a.Ask(WithPhotos(context.Background(), count), nil, nil, "Attach these photos to r1", func(context.Context, string, map[string]any) (json.RawMessage, error) {
					t.Error("photo proposal dispatched")
					return nil, nil
				})
				want := Proposal{Kind: "append_photos", RequestID: "r1", Cover: cover}
				if err != nil || reply.Proposal == nil || !reflect.DeepEqual(*reply.Proposal, want) || requests != 1 || reply.Text != "Pending review." {
					t.Fatalf("reply=%+v err=%v requests=%d", reply, err, requests)
				}
			})
		}
	}
}

func TestPhotoCapabilityDisabledAndScoped(t *testing.T) {
	base := context.Background()
	for _, ctx := range []context.Context{base, WithPhotos(base, -1), WithPhotos(base, 0), WithPhotos(base, 11), WithPhotos(base, int(^uint(0)>>1)), WithPhotos(WithPhotos(base, 2), 0)} {
		a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
			q := readWire(t, r)
			if len(q.Tools) != 9 || strings.Contains(q.Messages[0].Content, "append_photos") {
				t.Error("disabled photo capability exposed")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, completion("", call("append_photos", `{"request_id":"r1","cover":0}`)))
		})
		reply, err := a.Ask(ctx, nil, nil, "Attach photos", nil)
		if err != errTool || reply != (Reply{}) {
			t.Fatalf("disabled photo call = %+v, %v", reply, err)
		}
	}
}

func TestPhotoArgumentsRejectedBeforeEffects(t *testing.T) {
	for _, args := range []string{
		`{}`, `null`, `[]`,
		`{"request_id":"r1"}`, `{"cover":0}`,
		`{"request_id":"","cover":0}`, `{"request_id":"\u00a0\u2003","cover":0}`,
		`{"request_id":12,"cover":0}`, `{"request_id":null,"cover":0}`,
		`{"request_id":"` + strings.Repeat("r", 129) + `","cover":0}`,
		`{"request_id":"r1","cover":-1}`, `{"request_id":"r1","cover":3}`,
		`{"request_id":"r1","cover":1.5}`, `{"request_id":"r1","cover":"1"}`,
		`{"request_id":"r1","cover":null}`, `{"request_id":"r1","cover":true}`,
		`{"request_id":"r1","cover":[]}`, `{"request_id":"r1","cover":{}}`,
		`{"request_id":"r1","cover":1e1000}`,
		`{"request_id":"r1","cover":0,"cover":1}`,
		`{"request_id":"r1","request_id":"r2","cover":0}`,
		`{"request_id":"r1","cover":0} {}`,
		`{"request_id":"r1","cover":0,"urls":["https://example.invalid/photo"]}`,
		`{"request_id":"r1","cover":0,"file_id":"private-file"}`,
		`{"request_id":"r1","cover":0,"bytes":"cGhvdG8="}`,
		`{"request_id":"r1","cover":0,"confirm":true}`,
	} {
		t.Run(args[:min(len(args), 70)], func(t *testing.T) {
			a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
				readWire(t, r)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, completion("", call("append_photos", args)))
			})
			reply, err := a.Ask(WithPhotos(context.Background(), 2), nil, nil, "Attach photos", func(context.Context, string, map[string]any) (json.RawMessage, error) {
				t.Error("invalid proposal dispatched")
				return nil, nil
			})
			if err != errTool || reply != (Reply{}) {
				t.Fatalf("invalid photo call = %+v, %v", reply, err)
			}
		})
	}
}

func TestPhotoTargetReadThenProposal(t *testing.T) {
	requests, reads := 0, 0
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		q := readWire(t, r)
		requests++
		if len(q.Tools) != 10 {
			t.Error("photo capability lost across read")
		}
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			fmt.Fprint(w, completion("", call("tentura_request_search", `{"query":"garden"}`)))
			return
		}
		fmt.Fprint(w, completion("", call("append_photos", `{"request_id":"r1","cover":2}`)))
	})
	reply, err := a.Ask(WithPhotos(context.Background(), 2), nil, nil, "Add these to my garden request; use the second as cover", func(_ context.Context, name string, args map[string]any) (json.RawMessage, error) {
		reads++
		if name != "tentura_request_search" || args["query"] != "garden" {
			t.Errorf("unexpected read %s %v", name, args)
		}
		return json.RawMessage(`{"items":[{"id":"r1","title":"Garden"}]}`), nil
	})
	if err != nil || reply.Proposal == nil || reply.Proposal.RequestID != "r1" || reply.Proposal.Cover != 2 || requests != 2 || reads != 1 {
		t.Fatalf("reply=%+v err=%v requests=%d reads=%d", reply, err, requests, reads)
	}
}

func TestPhotoCapabilityConcurrentIsolation(t *testing.T) {
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		q := readWire(t, r)
		var input struct {
			Input string `json:"input"`
		}
		if err := json.Unmarshal([]byte(q.Messages[1].Content), &input); err != nil {
			t.Error(err)
		}
		want := 9
		if input.Input != "none" {
			want = 10
			if !strings.Contains(q.Messages[0].Content, input.Input+" photos") {
				t.Error("photo count crossed concurrent calls")
			}
		}
		if len(q.Tools) != want {
			t.Errorf("got %d tools, want %d", len(q.Tools), want)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, completion("ok"))
	})
	var wg sync.WaitGroup
	for _, count := range []int{0, 1, 10, 0, 2, 0, 5} {
		wg.Go(func() {
			ctx, input := context.Background(), "none"
			if count != 0 {
				ctx, input = WithPhotos(ctx, count), fmt.Sprint(count)
			}
			if _, err := a.Ask(ctx, nil, nil, input, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	// The original Agent and unwrapped context remain photo-free after all calls.
	if _, err := a.Ask(context.Background(), nil, nil, "none", nil); err != nil {
		t.Fatal(err)
	}
}
