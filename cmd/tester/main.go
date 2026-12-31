// Command tester runs real chat turns against dev without a Telegram connection.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/app"
	"github.com/Intersubjective/tentura-assistant/internal/store"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
)

type chat struct {
	replies []string
	buttons []telegram.Button
	auth    string
}

func (c *chat) Send(_ context.Context, _ int64, text string, buttons []telegram.Button) error {
	c.replies = append(c.replies, text)
	for _, b := range buttons {
		if b.URL != "" {
			c.auth = b.URL
		}
		c.buttons = append(c.buttons, b)
	}
	return nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	lang := flag.String("lang", "en", "Telegram language code")
	flag.Parse()
	ctx := context.Background()
	key := make([]byte, 32)
	rand.Read(key)
	if k := os.Getenv("STATE_KEY"); k != "" {
		var err error
		key, err = base64.StdEncoding.DecodeString(k)
		if err != nil || len(key) != 32 {
			return errors.New("bad STATE_KEY")
		}
	}
	model, err := agent.New(os.Getenv("LLM_BASE_URL"), os.Getenv("LLM_API_KEY"), os.Getenv("LLM_MODEL"))
	if err != nil {
		return errors.New("check LLM settings")
	}
	db, err := store.Open(ctx, "postgres://postgres@127.0.0.1:5432/assistant_tester?sslmode=disable", key)
	if err != nil {
		return errors.New("tester database unavailable")
	}
	defer db.Close()
	b := newBrowser()
	client, err := b.register()
	if err != nil {
		return err
	}
	c := new(chat)
	a := app.New(db, c, client, model, local, origin, "qa_bot")
	id := int64(0)
	send := func(ctx context.Context, text, press string) {
		id++
		a.Handle(ctx, telegram.Event{User: 1, ID: id, Language: *lang, Text: text, Callback: press})
	}
	defer send(ctx, "/disconnect", "")
	emit := json.NewEncoder(os.Stdout)
	var last []telegram.Button
	turn := func(line string) error {
		*c = chat{}
		start := time.Now()
		var trace agent.Trace
		tc := agent.WithTrace(ctx, &trace)
		if n, ok := strings.CutPrefix(line, "/press "); ok {
			i, _ := strconv.Atoi(n)
			if i < 1 || i > len(last) || last[i-1].Data == "" {
				trace.Errors = append(trace.Errors, "invalid button")
			} else {
				send(tc, "", last[i-1].Data)
			}
		} else {
			send(tc, line, "")
		}
		if c.auth != "" {
			nonce, err := b.connect(c.auth, a.HTTP())
			if err != nil {
				return err
			}
			send(tc, "/start "+nonce, "")
		}
		var buttons []string
		for _, btn := range c.buttons {
			buttons = append(buttons, btn.Label)
		}
		if len(buttons) > 0 {
			last = c.buttons
		}
		return emit.Encode(struct {
			agent.Trace
			Input   string   `json:"input"`
			Replies []string `json:"replies"`
			Buttons []string `json:"buttons"`
			Latency int64    `json:"latency_ms"`
		}{trace, line, c.replies, buttons, time.Since(start).Milliseconds()})
	}
	if err = turn("/connect"); err != nil {
		return err
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "/quit" {
			break
		}
		if err = turn(line); err != nil {
			return err
		}
	}
	return scanner.Err()
}
