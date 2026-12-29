package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestEndpointURLBoundaries(t *testing.T) {
	for _, raw := range []string{"https://example.com:0", "https://example.com:65536", "https://example.com?", "https://user@example.com", "http://192.0.2.1", "://bad"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := endpointURL(raw); err != errConfig {
				t.Fatalf("endpointURL(%q) error = %v, want invalid configuration", raw, err)
			}
		})
	}
	for raw, want := range map[string]string{
		"https://example.com/v1///": "https://example.com/v1/",
		"http://[::1]:65535":        "http://[::1]:65535/",
		"http://LOCALHOST/v1":       "http://LOCALHOST/v1/",
	} {
		u, err := endpointURL(raw)
		if err != nil || u.String() != want {
			t.Fatalf("endpointURL(%q) = %v, %v; want %q", raw, u, err, want)
		}
	}
}

func TestStrictObjectMalformedBoundaries(t *testing.T) {
	for _, raw := range []string{"", "[]", "{", `{"x"}`, `{"x":`, `{"x":1,}`, `{"x":1} false`, `{"x":1,"\u0078":2}`} {
		if _, err := strictObject(raw); err != errTool {
			t.Errorf("strictObject(%q) error = %v, want rejected tool", raw, err)
		}
	}
	obj, err := strictObject(` {"x":"ok","items":["one","two"]} `)
	if err != nil || obj["x"] != "ok" || len(obj) != 2 {
		t.Fatalf("valid object = %#v, %v", obj, err)
	}
}

func TestCredentialBoundaries(t *testing.T) {
	for _, tc := range []struct{ key, model string }{
		{"", "model"}, {" \t", "model"}, {"key\r\nheader", "model"},
		{strings.Repeat("k", 4097), "model"}, {"key", ""}, {"key", " \t"},
		{"key", strings.Repeat("m", 257)}, {"key", string([]byte{0xff})},
	} {
		if _, err := New("https://example.com/v1", tc.key, tc.model); err != errConfig {
			t.Errorf("invalid credentials error = %v, want invalid configuration", err)
		}
	}
	if _, err := New("https://example.com/v1", strings.Repeat("k", 4096), strings.Repeat("m", 256)); err != nil {
		t.Fatalf("boundary credentials rejected: %v", err)
	}
}

func TestReadCancellationPreservesContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, completion("", call("tentura_inbox", `{}`)))
	})
	reply, err := a.Ask(ctx, nil, nil, "read inbox", func(context.Context, string, map[string]any) (json.RawMessage, error) {
		cancel()
		return nil, fmt.Errorf("private read failure")
	})
	if err != context.Canceled || reply != (Reply{}) {
		t.Fatalf("canceled read = %+v, %v; want empty reply and context cancellation", reply, err)
	}
}

func TestMalformedCallIdentityHasNoEffects(t *testing.T) {
	for _, tc := range []struct{ id, kind string }{
		{"", "function"}, {strings.Repeat("i", 129), "function"}, {"call_1", "other"},
	} {
		t.Run(tc.kind+fmt.Sprint(len(tc.id)), func(t *testing.T) {
			a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
				c := call("tentura_inbox", `{}`)
				c["id"], c["type"] = tc.id, tc.kind
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, completion("", c))
			})
			reply, err := a.Ask(context.Background(), nil, nil, "read inbox", func(context.Context, string, map[string]any) (json.RawMessage, error) {
				t.Error("malformed identity reached read callback")
				return json.RawMessage(`{}`), nil
			})
			if err != errTool || reply != (Reply{}) {
				t.Fatalf("malformed call = %+v, %v; want rejected tool", reply, err)
			}
		})
	}
}
