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
			return json.RawMessage(`{"code":"confirmation_required","operation_id":"server-id","summary":"The outward text contains a stored contact detail. Confirm publication."}`), nil
		}
		if args["operation_id"] == "server-id" && args["confirm"] == true {
			return json.RawMessage(`{"request_id":"B123"}`), nil
		}
	}
	return nil, errors.New("unexpected call")
}

func (f *fake) Ask(ctx context.Context, h []agent.Message, m []string, input string, read func(context.Context, string, map[string]any) (json.RawMessage, error)) (agent.Reply, error) {
	if strings.HasPrefix(input, "[Application note") {
		return agent.Reply{Text: followUpDone}, nil
	}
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
	if len(f.calls) != 1 || !strings.Contains(f.text, "Body") {
		t.Fatal("private draft not saved", f.calls)
	}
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
	f.failSave = true
	f.send(a, 1, "draft")
	if len(f.calls) != 0 {
		t.Fatal(f.calls)
	}
	f.failSave = false
	f.send(a, 1, "draft")
	f.change = true
	f.send(a, 1, f.button(t))
	if strings.Contains(fmt.Sprint(f.calls), "publish") {
		t.Fatal(f.calls)
	}
}

func TestPublishIsExplicitAboutCurrentVersionAndServerWarnings(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	f.send(a, 1, "draft")
	if strings.Contains(f.text, "B123") || !strings.Contains(f.text, "My title") || !strings.Contains(f.text, "current version") {
		t.Errorf("unclear binding: %s", f.text)
	}
	f.send(a, 1, f.button(t))
	if !strings.Contains(f.text, "stored contact detail") {
		t.Errorf("missing reason: %s", f.text)
	}
	yes := f.button(t)
	f.send(a, 1, strings.Replace(yes, "yes:", "no:", 1))
	f.send(a, 1, yes)
	if strings.Count(fmt.Sprint(f.calls), "publish") != 1 {
		t.Fatal(f.calls)
	}
}

func TestMemoryControlsAndExpiry(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	for _, cmd := range []string{"/help", "/memory", "/clear", "/forget all", "/forget 0", "/unknown", "/connect"} {
		f.send(a, 1, cmd)
		if f.text == "" || f.asks > 0 {
			t.Fatal(cmd)
		}
	}
	f.send(a, 1, "store")
	ok := f.button(t)
	var s state
	if err := json.Unmarshal(f.data[1], &s); err != nil {
		t.Fatal(err)
	}
	s.Pending.Expires = time.Now().Add(-time.Minute)
	f.data[1], _ = json.Marshal(s)
	f.send(a, 1, ok)
	f.send(a, 1, "/memory")
	if strings.Contains(f.text, "Portugal") {
		t.Fatal("expired")
	}
	f.send(a, 1, "store")
	f.send(a, 1, f.button(t))
	f.send(a, 1, "/forget all")
	f.send(a, 1, "/memory")
	if strings.Contains(f.text, "Portugal") {
		t.Fatal("retained")
	}
}

func TestOAuthDocument(t *testing.T) {
	a, _ := setup()
	w := httptest.NewRecorder()
	a.HTTP().ServeHTTP(w, httptest.NewRequest("GET", ClientPath, nil))
	var m map[string]any
	if json.Unmarshal(w.Body.Bytes(), &m) != nil || m["client_id"] != "https://a.example/oauth/client.json" || m["token_endpoint_auth_method"] != "none" || fmt.Sprint(m["redirect_uris"]) != "[https://a.example/oauth/callback]" {
		t.Fatal(w.Body)
	}
}

func TestApprovalLimitsAndMalformedActions(t *testing.T) {
	a, f := setup()
	tr := &turn{App: a, ctx: t.Context(), user: 1}
	if tr.offer(agent.Proposal{Kind: "publish"}) == nil {
		t.Fatal("unprivileged publication")
	}
	for _, p := range []agent.Proposal{
		{Kind: "remember", Content: "  "}, {Kind: "remember", Content: strings.Repeat("x", 1025)},
		{Kind: "draft_request", Title: "x"}, {Kind: "draft_request", Title: strings.Repeat("🚀", 31)},
		{Kind: "draft_request", Title: "Hello", Description: strings.Repeat("x", 2049)},
	} {
		if err := tr.offer(p); err != nil || len(f.buttons) > 0 || tr.Pending != nil {
			t.Fatal("accepted invalid proposal", err)
		}
	}
	tr.Memories = make([]string, 16)
	if err := tr.offer(agent.Proposal{Kind: "remember", Content: "one more"}); err != nil || tr.Pending != nil {
		t.Fatal("memory overflow")
	}
	if _, err := tr.read(t.Context(), "tentura_request_publish", nil); err == nil || len(f.calls) > 0 {
		t.Fatal("read callback dispatched a write")
	}
}
func TestBudgetCannotBeResetWithClear(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	for range 30 {
		f.send(a, 1, "hello")
	}
	f.send(a, 1, "/clear")
	f.send(a, 1, "hello")
	if f.asks != 30 || !strings.Contains(f.text, "limit") {
		t.Fatal(f.asks, f.text)
	}
}

func TestApprovalBoundariesAndReceipts(t *testing.T) {
	a, f := setup()
	tr := &turn{App: a, ctx: t.Context(), user: 1}
	for _, p := range []agent.Proposal{
		{Kind: "remember", Content: strings.Repeat("x", 1024)},
	} {
		f.buttons = nil
		if err := tr.offer(p); err != nil || len(f.buttons) != 2 {
			t.Fatal("boundary rejected", err)
		}
	}
	f.connect(t, a, 2)
	f.send(a, 2, "store")
	f.send(a, 2, f.button(t))
	if !strings.HasPrefix(f.text, "Remembered.") {
		t.Fatal(f.text)
	}
	if !validDraft(agent.Proposal{Title: "abc", Description: strings.Repeat("x", 2048)}) || !validDraft(agent.Proposal{Title: strings.Repeat("a", 60)}) {
		t.Fatal("draft boundary rejected")
	}
	f.send(a, 2, "draft")
	f.send(a, 2, strings.Replace(f.button(t), "yes:", "no:", 1))
	if !strings.HasPrefix(f.text, "Cancelled.") {
		t.Fatal(f.text)
	}
}

type malformedDraft struct{ *fake }

func (m malformedDraft) Call(context.Context, string, string, map[string]any) (json.RawMessage, error) {
	return json.RawMessage(`{"code":"refused","request_id":"stale"}`), nil
}
func TestRefusalsCannotBecomeSuccess(t *testing.T) {
	a, f := setup()
	a.api = malformedDraft{f}
	f.connect(t, a, 1)
	f.send(a, 1, "draft")
	if len(f.buttons) != 0 || !strings.Contains(f.text, "did not accept") {
		t.Fatal(f.text)
	}
	tr := &turn{App: a, ctx: t.Context(), user: 1}
	for _, r := range []writeResult{{Code: "confirmation_required"}, {Code: "refused", ID: "draft"}, {ID: "different"}} {
		if err := tr.publicationResult(&approval{RequestID: "draft"}, r); err != nil || strings.Contains(f.text, "Published") || len(f.buttons) != 0 {
			t.Fatal(r, f.text, err)
		}
	}
}

func TestExpiredGrantBeforePlainChat(t *testing.T) {
	a, f := setup()
	f.connect(t, a, 1)
	var s state
	if err := json.Unmarshal(f.data[1], &s); err != nil {
		t.Fatal(err)
	}
	s.Token.Expires = time.Now().Add(-time.Hour)
	s.Token.Refresh = "revoked"
	f.data[1], _ = json.Marshal(s)
	f.send(a, 1, "hello")
	if f.asks != 0 || f.refreshes != 1 {
		t.Fatal("expired session reached model")
	}
	s.Token.Refresh = "R"
	f.data[1], _ = json.Marshal(s)
	f.send(a, 1, "hello")
	if f.asks != 1 || f.refreshes != 2 || !strings.Contains(string(f.data[1]), "R2") {
		t.Fatal("did not persist refreshed session")
	}
}

type shutdownBot struct {
	*fake
	live bool
}

func (b *shutdownBot) Send(ctx context.Context, user int64, text string, buttons []telegram.Button) error {
	deadline, ok := ctx.Deadline()
	b.live = ctx.Err() == nil && ok && time.Until(deadline) <= 5*time.Second
	return b.fake.Send(ctx, user, text, buttons)
}

func (b *shutdownBot) Claim(ctx context.Context, id int64) (bool, error) { return false, ctx.Err() }

func TestShutdownNotification(t *testing.T) {
	for input, want := range map[string]string{"Привет": "Повторите сообщение", "Hello": "repeat your message"} {
		a, f := setup()
		b := &shutdownBot{fake: f}
		a.db, a.bot = b, b
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		a.Handle(ctx, telegram.Event{User: 42, Text: input})
		if !b.live || !strings.Contains(f.text, want) {
			t.Fatalf("live=%v text=%s", b.live, f.text)
		}
	}
}
