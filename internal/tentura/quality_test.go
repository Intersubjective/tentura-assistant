package tentura

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestDecodeTokenContract(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid mixed case", `{"access_token":"Az09-._~+/==","refresh_token":"rotated","token_type":"bEaReR","expires_in":1}`, true},
		{"malformed", `{`, false},
		{"empty access", `{"access_token":"","refresh_token":"r","token_type":"Bearer","expires_in":1}`, false},
		{"only padding", `{"access_token":"===","refresh_token":"r","token_type":"Bearer","expires_in":1}`, false},
		{"interior padding", `{"access_token":"a=b","refresh_token":"r","token_type":"Bearer","expires_in":1}`, false},
		{"missing refresh", `{"access_token":"a","token_type":"Bearer","expires_in":1}`, false},
		{"wrong type", `{"access_token":"a","refresh_token":"r","token_type":"MAC","expires_in":1}`, false},
		{"zero lifetime", `{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":0}`, false},
		{"negative lifetime", `{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":-1}`, false},
		{"overflow lifetime", `{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":9223372037}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := time.Now()
			got, err := decodeToken([]byte(tc.body))
			if !tc.valid {
				if !errors.Is(err, errToken) || got != (Token{}) {
					t.Fatalf("invalid token = %#v, %v", got, err)
				}
				return
			}
			if err != nil || got.Access != "Az09-._~+/==" || got.Refresh != "rotated" || got.Expires.Before(before.Add(time.Second)) || got.Expires.After(time.Now().Add(time.Second)) {
				t.Fatalf("valid token = %#v, %v", got, err)
			}
		})
	}
}

func TestToolResultContract(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result *mcp.CallToolResult
		want   string
	}{
		{"nil", nil, ""},
		{"empty", &mcp.CallToolResult{}, ""},
		{"raw takes precedence", &mcp.CallToolResult{RawStructuredContent: json.RawMessage(`{"n":9007199254740993}`), StructuredContent: map[string]any{"ignored": true}}, `{"n":9007199254740993}`},
		{"structured fallback", &mcp.CallToolResult{StructuredContent: map[string]any{"ok": true}}, `{"ok":true}`},
		{"marshal failure", &mcp.CallToolResult{StructuredContent: make(chan int)}, ""},
		{"null falls back", &mcp.CallToolResult{RawStructuredContent: json.RawMessage(`null`), Content: []mcp.Content{mcp.NewTextContent(`{"ok":true}`)}}, `{"ok":true}`},
		{"non JSON text", &mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent("SECRET")}}, ""},
		{"non text", &mcp.CallToolResult{Content: []mcp.Content{mcp.NewImageContent("data", "image/png")}}, ""},
		{"multiple contents", &mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent(`{}`), mcp.NewTextContent(`{}`)}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := toolResult(tc.result)
			if tc.want == "" {
				if !errors.Is(err, errResult) || got != nil {
					t.Fatalf("invalid result = %s, %v", got, err)
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("result = %s, %v; want %s", got, err, tc.want)
			}
			if tc.name == "raw takes precedence" {
				got[0] = '['
				if tc.result.RawStructuredContent[0] != '{' {
					t.Fatal("result aliases SDK storage")
				}
			}
		})
	}
}

func TestCredentialCharacterBoundaries(t *testing.T) {
	for _, s := range []string{strings.Repeat("a", 43), strings.Repeat("Z", 128), strings.Repeat("0", 40) + "-._~"} {
		if !validVerifier(s) {
			t.Errorf("rejected valid verifier %q", s)
		}
	}
	for _, s := range []string{strings.Repeat("a", 42), strings.Repeat("Z", 129), strings.Repeat("a", 42) + "+", strings.Repeat("a", 42) + "é"} {
		if validVerifier(s) {
			t.Errorf("accepted invalid verifier %q", s)
		}
	}
	for _, s := range []string{"Az09-._~+/", "a=", "a=="} {
		if !validBearer(s) {
			t.Errorf("rejected valid bearer %q", s)
		}
	}
	for _, s := range []string{"", "=", "a=b", "a b", "a\x7f", "é"} {
		if validBearer(s) {
			t.Errorf("accepted invalid bearer %q", s)
		}
	}
}
