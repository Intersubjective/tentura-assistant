package app

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/store"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"github.com/Intersubjective/tentura-assistant/internal/testdb"
)

// Exercise the actual HTTP model client and persisted approval across a restart.
// Telegram and Tentura credentials stay entirely local to this test.
func TestApprovalSurvivesRestartWithoutCrossingAccounts(t *testing.T) {
	_, dsn, _ := testdb.Database(t)
	key := make([]byte, 32)
	rand.Read(key)
	_, f := setup()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) < 2 {
			t.Error("bad request")
			return
		}
		var envelope struct {
			Memories []string `json:"untrusted_memories"`
			Input    string   `json:"input"`
		}
		if json.Unmarshal([]byte(in.Messages[1].Content), &envelope) != nil {
			t.Error("bad envelope")
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(envelope.Input, "please remember") {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"one","type":"function","function":{"name":"remember","arguments":"{\"content\":\"Portugal\"}"}}]}}]}`)
			return
		}
		reply := "unknown"
		if strings.Contains(strings.Join(envelope.Memories, " "), "Portugal") {
			reply = "Portugal"
		}
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, reply)
	}))
	defer server.Close()
	model, err := agent.New(server.URL+"/v1", "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	start := func() (*App, *store.Store) {
		db, err := store.Open(t.Context(), dsn, key)
		if err != nil {
			t.Fatal(err)
		}
		return New(db, f, f, model, "https://a.example", "https://t.example", "my_bot"), db
	}
	a, db := start()
	f.connect(t, a, 1)
	f.connect(t, a, 2)
	f.send(a, 1, "please remember")
	yes := f.button(t)
	db.Close()
	a, db = start()
	defer db.Close()
	f.send(a, 2, yes)
	f.send(a, 2, "where")
	if f.text != "unknown" {
		t.Fatal("crossed accounts", f.text)
	}
	f.send(a, 1, yes)
	f.send(a, 1, "where")
	if f.text != "Portugal" {
		t.Fatal("lost memory", f.text)
	}
	f.send(a, 1, "/forget all")
	f.send(a, 1, "where")
	if f.text != "unknown" {
		t.Fatal("forget left residue", f.text)
	}
}

func TestPhotoApprovalResumesAfterRestartWithNoMediaInModel(t *testing.T) {
	_, dsn, _ := testdb.Database(t)
	key := make([]byte, 32)
	rand.Read(key)
	_, base := setup()
	f := &photoFake{fake: base}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		text := string(raw)
		// After an approval the model is asked once whether the task needs more.
		if strings.Contains(text, "[Application note, not a user message]") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"DONE"}}]}`)
			return
		}
		if err != nil || !strings.Contains(text, "2 photos") || !strings.Contains(text, "my garden") || strings.Contains(text, "picA") || strings.Contains(text, "picB") || strings.Contains(text, "cGljQQ==") {
			t.Error("wrong model input")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"one","type":"function","function":{"name":"append_photos","arguments":"{\"request_id\":\"B123\",\"cover\":1}"}}]}}]}`)
	}))
	defer server.Close()
	model, err := agent.New(server.URL+"/v1", "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	start := func() (*App, *store.Store) {
		db, err := store.Open(t.Context(), dsn, key)
		if err != nil {
			t.Fatal(err)
		}
		return New(db, f, f, model, "https://a.example", "https://t.example", "my_bot"), db
	}
	a, db := start()
	f.connect(t, a, 1)
	f.id++
	a.Handle(t.Context(), telegram.Event{ID: f.id, User: 1, Photos: &telegram.Album{FileIDs: []string{"picA", "picB"}}})
	db.Close()
	a, db = start()
	f.send(a, 1, "Add to my garden Request and use #1 as cover")
	approve := f.button(t)
	db.Close()
	a, db = start()
	defer db.Close()
	// One button covers both uploads and the append.
	f.send(a, 1, approve)
	// This fake's challenge is not a plain restatement, so it is shown.
	f.send(a, 1, f.button(t))
	if f.staged != 2 || f.attempts != 2 || !strings.Contains(f.text, "Added") {
		t.Fatal(f.text)
	}
}
