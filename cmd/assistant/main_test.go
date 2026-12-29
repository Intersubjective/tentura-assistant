package main

import (
	"context"
	"encoding/base64"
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
	enqueue(ctx, telegram.Event{User: 2, ID: 3})
	if <-done != 3 || ctx.Err() != nil {
		t.Fatal("blocked other chat or reordered same chat")
	}
	close(block)
	wait()
	if <-done != 1 || <-done != 2 {
		t.Fatal("wrong order")
	}
}
