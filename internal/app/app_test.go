package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

type fake struct {
	data                                map[int64][]byte
	claimed                             map[int64]bool
	id                                  int64
	text                                string
	buttons                             []telegram.Button
	exchanges, refreshes, revokes, asks int
	calls                               []string
	change                              bool
	failSave                            bool
}

func (f *fake) Load(_ context.Context, u int64) ([]byte, int64, error) { return f.data[u], 0, nil }
func (f *fake) Save(_ context.Context, u, v int64, b []byte) error {
	if f.failSave {
		return errors.New("db")
	}
	f.data[u] = b
	return nil
}
func (f *fake) Claim(_ context.Context, id int64) (bool, error) {
	if f.claimed[id] {
		return false, nil
	}
	f.claimed[id] = true
	return true, nil
}
func (f *fake) WithLock(_ context.Context, u int64, fn func() error) error { return fn() }
func (f *fake) Send(_ context.Context, u int64, text string, b []telegram.Button) error {
	f.text = text
	f.buttons = b
	return nil
}
func (f *fake) Authorize(state, v string) string {
	return "https://t.example/oauth/authorize?state=" + state
}
func (f *fake) Exchange(_ context.Context, c, v string) (tentura.Token, error) {
	f.exchanges++
	if c != "secret" || len(v) < 43 {
		return tentura.Token{}, errors.New("bad exchange")
	}
	return tentura.Token{Access: "A", Refresh: "R", Expires: time.Now().Add(time.Hour)}, nil
}
func (f *fake) Refresh(_ context.Context, r string) (tentura.Token, error) {
	f.refreshes++
	if r != "R" {
		return tentura.Token{}, errors.New("bad refresh")
	}
	return tentura.Token{Access: "B", Refresh: "R2", Expires: time.Now().Add(time.Hour)}, nil
}
func (f *fake) Revoke(_ context.Context, r string) error { f.revokes++; return nil }
func (f *fake) Call(_ context.Context, a, tool string, args map[string]any) (json.RawMessage, error) {
	f.calls = append(f.calls, tool)
	switch tool {
	case "tentura_field_search":
		if a == "A" {
			return nil, tentura.ErrUnauthorized
		}
		return json.RawMessage(`{"people":[]}`), nil
	case "tentura_request_draft":
		if args["title"] == "My title" && args["description"] == "Body" && args["operation_id"] != "" {
			return json.RawMessage(`{"request_id":"B123"}`), nil
		}
	case "tentura_request_get":
		title := "My title"
		if f.change {
			title = "changed"
		}
		return json.RawMessage(fmt.Sprintf(`{"id":"B123","title":{"text":%q,"by":"self"},"description":{"text":"Body","by":"self"}}`, title)), nil
	case "tentura_request_publish":
		if args["request_id"] != "B123" {
			break
		}
		if args["confirm"] == nil {
			return json.RawMessage(`{"code":"confirmation_required","operation_id":"server-id","summary":"Publish this Request"}`), nil
		}
		if args["operation_id"] == "server-id" && args["confirm"] == true {
			return json.RawMessage(`{"request_id":"B123"}`), nil
		}
	}
	return nil, errors.New("unexpected call")
}
func (f *fake) Ask(ctx context.Context, h []agent.Message, m []string, input string, read func(context.Context, string, map[string]any) (json.RawMessage, error)) (agent.Reply, error) {
	f.asks++
	switch input {
	case "store":
		return agent.Reply{Proposal: &agent.Proposal{Kind: "remember", Content: "Portugal"}}, nil
	case "draft":
		return agent.Reply{Proposal: &agent.Proposal{Kind: "draft_request", Title: "My title", Description: "Body"}}, nil
	case "search":
		_, err := read(ctx, "tentura_field_search", map[string]any{"query": "solar"})
		return agent.Reply{Text: "done"}, err
	}
	return agent.Reply{Text: fmt.Sprint(len(h), m)}, nil
}
func setup() (*App, *fake) {
	f := &fake{data: map[int64][]byte{}, claimed: map[int64]bool{}}
	return New(f, f, f, f, "https://a.example", "https://t.example", "my_bot"), f
}
func (f *fake) send(a *App, u int64, text string) {
	f.id++
	e := telegram.Event{ID: f.id, User: u, Text: text}
	if strings.HasPrefix(text, "#") {
		e.Callback = text[1:]
		e.Text = ""
	}
	f.buttons = nil
	f.text = ""
	a.Handle(context.Background(), e)
}
func (f *fake) button(t *testing.T) string {
	t.Helper()
	if len(f.buttons) == 0 || f.buttons[0].Data == "" {
		t.Fatalf("missing action %q", f.text)
	}
	return "#" + f.buttons[0].Data
}
func (f *fake) connect(t *testing.T, a *App, u int64) {
	t.Helper()
	f.send(a, u, "/start")
	if len(f.buttons) != 1 {
		t.Fatal(f.text)
	}
	l, _ := url.Parse(f.buttons[0].URL)
	cb := "/oauth/callback?state=" + l.Query().Get("state") + "&code=secret&iss=https%3A%2F%2Ft.example"
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.HTTP().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	if get(strings.Replace(cb, "t.example", "evil.example", 1)).Code != 400 {
		t.Fatal("issuer")
	}
	w := get(cb)
	n := regexp.MustCompile(`https://t.me/my_bot\?start=([A-Za-z0-9_-]+)`).FindStringSubmatch(w.Body.String())
	if len(n) != 2 || strings.Contains(w.Body.String(), "secret") || get(cb).Code != 400 {
		t.Fatal(w.Body.String())
	}
	before := f.exchanges
	f.send(a, 99, "/start "+n[1])
	if f.exchanges != before {
		t.Fatal("forwarded")
	}
	f.send(a, u, "/start "+n[1])
	if f.exchanges != before+1 {
		t.Fatal("exchange failed", f.text)
	}
}
func TestConnectionIsolationMemoryAndDisconnect(t *testing.T) {
	a, f := setup()
	f.send(a, 1, "hello")
	if f.asks != 0 {
		t.Fatal("before consent")
	}
	f.connect(t, a, 1)
	f.connect(t, a, 2)
	f.send(a, 1, "store")
	ok := f.button(t)
	f.send(a, 2, ok)
	f.send(a, 1, "/memory")
	if strings.Contains(f.text, "Portugal") {
		t.Fatal("cross-user approval")
	}
	f.send(a, 1, ok)
	f.send(a, 1, ok)
	f.send(a, 1, "hi")
	if strings.Count(f.text, "Portugal") != 1 {
		t.Fatal(f.text)
	}
	f.send(a, 2, "hi")
	if strings.Contains(f.text, "Portugal") {
		t.Fatal("leak")
	}
	f.send(a, 1, "/forget 1")
	f.send(a, 1, "hi")
	if strings.Contains(f.text, "Portugal") {
		t.Fatal("memory survived")
	}
	f.send(a, 1, "/disconnect")
	if f.revokes == 0 || strings.Contains(string(f.data[1]), "Portugal") {
		t.Fatal("disconnect")
	}
	before := f.asks
	f.send(a, 1, "hi")
	if f.asks != before {
		t.Fatal("still connected")
	}
}
func TestRefreshAndReplay(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	f.send(a, 1, "search")
	if f.refreshes != 1 || f.text != "done" || !strings.Contains(string(f.data[1]), "R2") {
		t.Fatal(f.text)
	}
	f.id--
	f.send(a, 1, "search")
	if f.asks != 1 {
		t.Fatal("duplicate")
	}
}
func TestTwoDistinctPublicationApprovals(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	f.send(a, 1, "draft")
	if len(f.calls) != 0 || !strings.Contains(f.text, "Body") {
		t.Fatal("premature write")
	}
	f.send(a, 1, f.button(t))
	publish := f.button(t)
	if strings.Contains(fmt.Sprint(f.calls), "publish") {
		t.Fatal("early publish")
	}
	f.send(a, 1, publish)
	second := f.button(t)
	if second == publish || !strings.Contains(f.text, "Body") {
		t.Fatal("approval not bound")
	}
	f.send(a, 1, second)
	if !strings.Contains(strings.ToLower(f.text), "published") {
		t.Fatal(f.text)
	}
	f.send(a, 1, second)
	if strings.Count(fmt.Sprint(f.calls), "publish") != 2 {
		t.Fatal(f.calls)
	}
}
func TestChangedDraftAndFailedPersistenceBlockWrites(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	f.send(a, 1, "draft")
	ok := f.button(t)
	f.failSave = true
	f.send(a, 1, ok)
	if len(f.calls) != 0 {
		t.Fatal(f.calls)
	}
	f.failSave = false
	f.send(a, 1, ok)
	f.change = true
	f.send(a, 1, f.button(t))
	if strings.Contains(fmt.Sprint(f.calls), "publish") {
		t.Fatal(f.calls)
	}
}
