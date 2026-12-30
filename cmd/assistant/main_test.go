package main

import (
	"context"
	"encoding/base64"
	"github.com/Intersubjective/tentura-assistant/internal/app"
	"github.com/Intersubjective/tentura-assistant/internal/testdb"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/telegram"
)

func TestConfig(t *testing.T) {
	for k, v := range map[string]string{"TELEGRAM_TOKEN": "bot-secret", "TENTURA_ORIGIN": "https://tentura.test", "PUBLIC_ORIGIN": "https://assistant.test", "LLM_BASE_URL": "https://provider.test/v1", "LLM_API_KEY": "secret", "LLM_MODEL": "test", "DATABASE_URL": "postgres://postgres@localhost/test", "STATE_KEY": base64.StdEncoding.EncodeToString(make([]byte, 32))} {
		t.Setenv(k, v)
	}
	c, err := load()
	if err != nil || len(c.key) != 32 {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"TELEGRAM_TOKEN": "", "PUBLIC_ORIGIN": "http://a.test", "TENTURA_ORIGIN": "https://evil.test/abc", "STATE_KEY": "abc", "LLM_MODEL": ""} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := load(); err == nil {
				t.Fatal("accepted invalid", k)
			}
		})
	}
}

func TestIndependentChatsStayOrdered(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	block := make(chan struct{})
	done := make(chan int64, 3)
	enqueue, wait := workers(ctx, func(ctx context.Context, e telegram.Event) {
		if e.ID == 1 {
			select {
			case <-block:
			case <-ctx.Done():
			}
		}
		done <- e.ID
	})
	enqueue(ctx, telegram.Event{User: 1, ID: 1})
	enqueue(ctx, telegram.Event{User: 1, ID: 2})
	enqueue(ctx, telegram.Event{User: 9, ID: 3})
	if <-done != 3 || ctx.Err() != nil {
		t.Fatal("blocked other chat or reordered same chat")
	}
	close(block)
	wait()
	if <-done != 1 || <-done != 2 {
		t.Fatal("wrong order")
	}
}

func TestStartupRejectsInvalidSettingsWithoutDialing(t *testing.T) {
	c := config{issuer: "https://tentura.test", public: "https://assistant.test", base: "https://llm.test/v1", apiKey: "example", model: "m"}
	for _, bad := range []config{{}, {issuer: c.issuer, public: c.public}, c} {
		if err := run(t.Context(), bad); err == nil {
			t.Fatal("bad settings accepted")
		}
	}
}

func TestServeHealthAndStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	b := new(localBot)
	a := app.New(nil, b, nil, nil, "https://a.example", "https://t.example", "test_bot")
	result := make(chan error, 1)
	go func() { result <- serve(ctx, listener, a, b) }()
	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get("http://" + listener.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown timeout")
	}
}

type localBot struct{}

func (*localBot) Run(ctx context.Context, _ func(context.Context, telegram.Event)) { <-ctx.Done() }
func (*localBot) Send(context.Context, int64, string, []telegram.Button) error     { return nil }

func TestConnectedStartupCannotBindBusyPort(t *testing.T) {
	_, dsn, _ := testdb.Database(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	c := config{addr: listener.Addr().String(), dsn: dsn, key: make([]byte, 32)}
	if err := runConnected(t.Context(), c, nil, "test_bot", nil, nil); err == nil || err.Error() != "cannot bind LISTEN_ADDR" {
		t.Fatal(err)
	}
}
func TestStartRequiresConfig(t *testing.T) {
	t.Setenv("TELEGRAM_TOKEN", "")
	if start() == nil {
		t.Fatal("missing Telegram token accepted")
	}
}

func TestVoiceBurstReservesTextCapacity(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	release := make(chan struct{})
	started := make(chan int64, 10)
	enqueue, wait := workers(ctx, func(ctx context.Context, e telegram.Event) {
		started <- e.ID
		if e.Voice != nil {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	for i := int64(1); i <= maxVoiceTurns+1; i++ {
		enqueue(ctx, telegram.Event{User: i, ID: i, Voice: &telegram.Voice{}})
	}
	enqueue(ctx, telegram.Event{User: maxVoiceTurns + 1, ID: 20, Text: "after voice"})
	enqueue(ctx, telegram.Event{User: 99, ID: 21, Text: "independent"})
	for range maxVoiceTurns + 1 {
		select {
		case id := <-started:
			if id > maxVoiceTurns && id != 21 {
				t.Fatal("voice limit or order violated", id)
			}
		case <-ctx.Done():
			t.Fatal("starved text")
		}
	}
	close(release)
	wait()
	if <-started != maxVoiceTurns+1 || <-started != 20 {
		t.Fatal("voice overtaken")
	}
}
