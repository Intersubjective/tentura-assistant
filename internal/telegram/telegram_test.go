package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	tgbot "github.com/go-telegram/bot"
)

const testToken = "123:local-test-secret"

type request struct {
	method string
	fields map[string]string
}
type fakeAPI struct {
	mu      sync.Mutex
	calls   []request
	batches []string
	failure string
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(1 << 20); err != nil && r.Header.Get("Content-Type") != "" {
		http.Error(w, "bad form", 400)
		return
	}
	fields := make(map[string]string)
	for k := range r.Form {
		fields[k] = r.FormValue(k)
	}
	method := strings.TrimPrefix(r.URL.Path, "/bot"+testToken+"/")
	f.mu.Lock()
	f.calls = append(f.calls, request{method, fields})
	result := "true"
	switch method {
	case "getUpdates":
		if len(f.batches) > 0 {
			result, f.batches = f.batches[0], f.batches[1:]
		} else {
			f.mu.Unlock()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
			fmt.Fprint(w, `{"ok":true,"result":[]}`)
			return
		}
	case "sendMessage":
		result = `{"message_id":1}`
	}
	failure := f.failure
	f.mu.Unlock()
	if failure != "" && method == "sendMessage" {
		fmt.Fprint(w, failure)
		return
	}
	fmt.Fprintf(w, `{"ok":true,"result":%s}`, result)
}

func (f *fakeAPI) requests(method string) []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []request
	for _, c := range f.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func localBot(t *testing.T, f *fakeAPI) *Bot {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	b, err := newBot(testToken, tgbot.WithServerURL(server.URL), tgbot.WithHTTPClient(3*time.Second, server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewRejectsEmptyToken(t *testing.T) {
	for _, token := range []string{"", " \t\n"} {
		if _, err := New(token); err == nil {
			t.Fatal("expected invalid token error")
		}
	}
	// Construction must not contact Telegram or expose the token.
	if _, err := New(testToken); err != nil {
		t.Fatal(err)
	}
}

func TestRunPrivateUpdatesInOrderAndAcknowledgesCallbacks(t *testing.T) {
	f := &fakeAPI{batches: []string{`[
 {"update_id":1,"message":{"message_id":77,"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"hello"}},
 {"update_id":2,"message":{"chat":{"id":42,"type":"group"},"from":{"id":42},"text":"group"}},
 {"update_id":3,"message":{"chat":{"id":42,"type":"private"},"from":{"id":43},"text":"mismatch"}},
 {"update_id":4,"message":{"chat":{"id":42,"type":"private"},"text":"missing sender"}},
 {"update_id":5,"edited_message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"edited"}},
 {"update_id":6,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"caption":"caption"}},
 {"update_id":7,"callback_query":{"id":"cb-private","from":{"id":42},"message":{"date":1,"chat":{"id":42,"type":"private"},"from":{"id":123},"text":"bot message"},"data":"chosen"}},
 {"update_id":8,"callback_query":{"id":"cb-group","from":{"id":42},"message":{"date":1,"chat":{"id":42,"type":"supergroup"}},"data":"group"}},
 {"update_id":9,"callback_query":{"id":"cb-mismatch","from":{"id":43},"message":{"date":1,"chat":{"id":42,"type":"private"}},"data":"mismatch"}},
 {"update_id":10,"callback_query":{"id":"cb-inline","from":{"id":42},"inline_message_id":"inline","data":"inline"}},
 {"update_id":11,"callback_query":{"id":"cb-inaccessible","from":{"id":42},"message":{"date":0,"chat":{"id":42,"type":"private"}},"data":"old"}},
 {"update_id":12,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42,"is_bot":true},"text":"bot"}},
 {"update_id":13,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"last"}}
 ]`}}
	b := localBot(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var got []Event
	b.Run(ctx, func(ctx context.Context, e Event) {
		if e.Callback != "" {
			found := false
			for _, c := range f.requests("answerCallbackQuery") {
				if c.fields["callback_query_id"] == map[int64]string{7: "cb-private", 11: "cb-inaccessible"}[e.ID] {
					found = true
				}
			}
			if !found {
				t.Error("callback not acknowledged before handler")
			}
		}
		got = append(got, e)
		if e.ID == 13 {
			cancel()
		}
	})
	want := []Event{{ID: 1, User: 42, Text: "hello"}, {ID: 7, User: 42, Callback: "chosen"}, {ID: 11, User: 42, Callback: "old"}, {ID: 13, User: 42, Text: "last"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v; want %#v", got, want)
	}
	polls := f.requests("getUpdates")
	if len(polls) == 0 {
		t.Fatal("no polling")
	}
	var allowed []string
	if err := json.Unmarshal([]byte(polls[0].fields["allowed_updates"]), &allowed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(allowed, []string{"message", "callback_query"}) {
		t.Fatalf("allowed updates = %v", allowed)
	}
}

func TestRunSerializesHandlersAndCancels(t *testing.T) {
	f := &fakeAPI{batches: []string{`[
 {"update_id":1,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"one"}},
 {"update_id":2,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"two"}}
 ]`}}
	b := localBot(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	entered := make(chan int64, 2)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		b.Run(ctx, func(ctx context.Context, e Event) {
			entered <- e.ID
			if e.ID == 1 {
				select {
				case <-release:
				case <-ctx.Done():
				}
			} else {
				cancel()
			}
		})
		close(done)
	}()
	select {
	case id := <-entered:
		if id != 1 {
			t.Errorf("first ID = %d", id)
		}
	case <-ctx.Done():
		t.Fatal("no first event")
	}
	select {
	case id := <-entered:
		t.Errorf("overlapping handler for %d", id)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop")
	}
	select {
	case id := <-entered:
		if id != 2 {
			t.Errorf("second ID = %d", id)
		}
	default:
		t.Error("missing second event")
	}
}

func TestSendPlainUnicodeChunksAndButtons(t *testing.T) {
	f := &fakeAPI{}
	b := localBot(t, f)
	text := strings.Repeat("a", 4095) + "🙂" + strings.Repeat("界", 4098) + "*literal* https://example.com"
	buttons := []Button{{Label: "Choose", Data: "choose"}, {Label: "Open", URL: "https://example.com"}}
	if err := b.Send(context.Background(), 42, text, buttons); err != nil {
		t.Fatal(err)
	}
	calls := f.requests("sendMessage")
	if len(calls) < 3 {
		t.Fatalf("expected chunked messages, got %d", len(calls))
	}
	var joined strings.Builder
	for i, c := range calls {
		part := c.fields["text"]
		joined.WriteString(part)
		if !utf8.ValidString(part) || len(utf16.Encode([]rune(part))) > 4096 || part == "" {
			t.Fatalf("invalid chunk %d", i)
		}
		if c.fields["chat_id"] != "42" || c.fields["parse_mode"] != "" || c.fields["entities"] != "" {
			t.Errorf("unsafe send fields: %v", c.fields)
		}
		var preview struct {
			IsDisabled bool `json:"is_disabled"`
		}
		if err := json.Unmarshal([]byte(c.fields["link_preview_options"]), &preview); err != nil || !preview.IsDisabled {
			t.Errorf("previews not disabled: %v", c.fields)
		}
		if i < len(calls)-1 && c.fields["reply_markup"] != "" {
			t.Error("buttons should appear only on final chunk")
		}
	}
	if joined.String() != text {
		t.Fatal("Unicode text changed")
	}
	var keyboard struct {
		Rows [][]struct {
			Text, URL string
			Data      string `json:"callback_data"`
		} `json:"inline_keyboard"`
	}
	if err := json.Unmarshal([]byte(calls[len(calls)-1].fields["reply_markup"]), &keyboard); err != nil {
		t.Fatal(err)
	}
	if len(keyboard.Rows) != 2 || len(keyboard.Rows[0]) != 1 || keyboard.Rows[0][0].Data != "choose" || keyboard.Rows[1][0].URL != "https://example.com" {
		t.Fatalf("keyboard = %#v", keyboard)
	}
}

func TestSendValidatesBeforeWriting(t *testing.T) {
	tests := []struct {
		name    string
		user    int64
		text    string
		buttons []Button
	}{
		{"group", -42, "hello", nil}, {"zero user", 0, "hello", nil}, {"empty", 42, "", nil}, {"invalid UTF8", 42, string([]byte{255}), nil},
		{"empty label", 42, "hello", []Button{{Data: "x"}}}, {"no action", 42, "hello", []Button{{Label: "x"}}},
		{"two actions", 42, "hello", []Button{{Label: "x", Data: "x", URL: "https://example.com"}}},
		{"long data", 42, "hello", []Button{{Label: "x", Data: strings.Repeat("界", 22)}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAPI{}
			b := localBot(t, f)
			if err := b.Send(context.Background(), tt.user, tt.text, tt.buttons); err == nil {
				t.Error("expected validation error")
			}
			if len(f.requests("sendMessage")) != 0 {
				t.Error("invalid request reached API")
			}
		})
	}
}

func TestSendStopsOnFailureWithoutLeakingOrRetrying(t *testing.T) {
	f := &fakeAPI{failure: `{"ok":false,"error_code":429,"description":"` + testToken + `","parameters":{"retry_after":1}}`}
	b := localBot(t, f)
	err := b.Send(context.Background(), 42, strings.Repeat("x", 9000), nil)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("unsafe error: %v", err)
	}
	if n := len(f.requests("sendMessage")); n != 1 {
		t.Fatalf("send attempts = %d; want 1", n)
	}
}

func TestCanceledContext(t *testing.T) {
	f := &fakeAPI{}
	b := localBot(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.Send(ctx, 42, "hello", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send error = %v", err)
	}
	b.Run(ctx, func(context.Context, Event) { t.Error("handler called after cancellation") })
	if len(f.requests("getUpdates")) != 0 || len(f.requests("sendMessage")) != 0 {
		t.Error("API called with canceled context")
	}
}

func TestConcurrentRunWaitsWithoutReplacingHandler(t *testing.T) {
	f := &fakeAPI{batches: []string{`[{"update_id":1,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"hello"}}]`}}
	b := localBot(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	entered, done := make(chan struct{}), make(chan struct{})
	go func() {
		b.Run(ctx, func(ctx context.Context, _ Event) { close(entered); <-ctx.Done() })
		close(done)
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first Run did not start")
	}
	waitingCtx, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	waitingDone := make(chan struct{})
	go func() {
		b.Run(waitingCtx, func(context.Context, Event) { t.Error("waiting Run replaced active handler") })
		close(waitingDone)
	}()
	select {
	case <-waitingDone:
		t.Error("waiting Run returned before cancellation")
	case <-time.After(20 * time.Millisecond):
	}
	stopWaiting()
	select {
	case <-waitingDone:
	case <-ctx.Done():
		t.Fatal("waiting Run ignored cancellation")
	}
	// Exercise concurrent Send while the active handler is waiting.
	var sends sync.WaitGroup
	for i := 0; i < 8; i++ {
		sends.Add(1)
		go func(i int) {
			defer sends.Done()
			if err := b.Send(ctx, 42, fmt.Sprintf("message %d", i), nil); err != nil {
				t.Errorf("concurrent Send: %v", err)
			}
		}(i)
	}
	sends.Wait()
	if n := len(f.requests("sendMessage")); n != 8 {
		t.Errorf("concurrent sends = %d; want 8", n)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("active Run ignored cancellation")
	}
}

func TestRunRetainsPollingOffsetAcrossRestarts(t *testing.T) {
	f := &fakeAPI{}
	b := localBot(t, f)
	for _, id := range []int64{123, 124} {
		f.mu.Lock()
		f.batches = []string{fmt.Sprintf(`[{"update_id":%d,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"hello"}}]`, id)}
		f.mu.Unlock()
		before := len(f.requests("getUpdates"))
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		var received int64
		b.Run(ctx, func(_ context.Context, e Event) { received = e.ID; cancel() })
		cancel()
		if received != id {
			t.Fatalf("received ID = %d; want %d", received, id)
		}
		if id == 124 {
			polls := f.requests("getUpdates")
			if len(polls) <= before || polls[before].fields["offset"] != "124" {
				t.Fatalf("restart did not resume at offset 124: %v", polls)
			}
		}
	}
}

func TestSendChunkBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		chunks     int
	}{
		{"short", "plain *text* <tag> _literal_", 1},
		{"exact ASCII", strings.Repeat("a", 4096), 1},
		{"overflow ASCII", strings.Repeat("a", 4097), 2},
		{"exact supplementary", strings.Repeat("🙂", 2048), 1},
		{"overflow supplementary", strings.Repeat("🙂", 2049), 2},
		{"combining", strings.Repeat("e\u0301", 3000), 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAPI{}
			b := localBot(t, f)
			if err := b.Send(context.Background(), 42, tt.text, nil); err != nil {
				t.Fatal(err)
			}
			calls := f.requests("sendMessage")
			if len(calls) != tt.chunks {
				t.Fatalf("chunks = %d; want %d", len(calls), tt.chunks)
			}
			var joined strings.Builder
			for _, c := range calls {
				text := c.fields["text"]
				if !utf8.ValidString(text) || len(utf16.Encode([]rune(text))) > 4096 {
					t.Fatal("invalid chunk")
				}
				if c.fields["reply_markup"] != "" {
					t.Error("unexpected keyboard")
				}
				joined.WriteString(text)
			}
			if joined.String() != tt.text {
				t.Error("text changed")
			}
		})
	}
}

func TestDiscoverOwnUsername(t *testing.T) {
	for _, name := range []string{"my_test_bot", "evil/path?x=1", ""} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"ok":true,"result":{"id":123,"is_bot":true,"username":%q}}`, name)
		}))
		b, err := newBot(testToken, tgbot.WithServerURL(s.URL))
		if err != nil {
			t.Fatal(err)
		}
		got, err := b.Username(t.Context())
		s.Close()
		if name == "my_test_bot" {
			if err != nil || got != name {
				t.Fatal(err)
			}
		} else if err == nil {
			t.Fatal("invalid username accepted")
		}
	}
}
