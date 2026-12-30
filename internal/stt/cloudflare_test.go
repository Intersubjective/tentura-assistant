package stt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloudflare(t *testing.T) {
	id := strings.Repeat("a", 32)
	for _, pair := range [][2]string{{"", "token"}, {id, ""}, {"../path", "token"}} {
		if _, err := New(pair[0], pair[1]); err == nil {
			t.Fatal("invalid credentials accepted")
		}
	}
	c, err := New(id, "secret")
	if err != nil || c.endpoint != "https://api.cloudflare.com/client/v4/accounts/"+id+"/ai/run/@cf/openai/whisper-large-v3-turbo" {
		t.Fatal("endpoint")
	}
	for _, tc := range []struct {
		code       int
		body, want string
	}{
		{200, `{"success":true,"result":{"text":" привет "}}`, "привет"},
		{200, `{"success":true,"result":{"text":" "}}`, ""},
		{200, `{"success":false,"result":{"text":"ignored"}}`, ""},
		{200, "bad", ""}, {429, "secret", ""}, {500, "secret", ""}, {302, "", ""},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]string
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload["audio"] != "YWJj" || len(payload) != 1 {
				t.Error("wrong request")
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(tc.code)
			_, _ = w.Write([]byte(tc.body))
		}))
		c.endpoint = s.URL
		got, err := c.Transcribe(t.Context(), []byte("abc"), 3)
		s.Close()
		if got != tc.want || (err == nil) != (tc.want != "") || err != nil && err != errSTT {
			t.Errorf("%d: %q %v", tc.code, got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Transcribe(ctx, nil, 1); err == nil {
		t.Fatal("canceled")
	}
}
