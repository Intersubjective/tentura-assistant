// Command assistant runs a single long-polling Telegram bot and its public
// OAuth callback behind a TLS-terminating reverse proxy.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/app"
	"github.com/Intersubjective/tentura-assistant/internal/store"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

type config struct {
	bot, public, issuer, base, apiKey, model, dsn, addr string
	key                                                 []byte
}

func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && "https://"+u.Host == raw
}

func load() (config, error) {
	var c config
	for name, dst := range map[string]*string{"TELEGRAM_TOKEN": &c.bot, "PUBLIC_ORIGIN": &c.public, "TENTURA_ORIGIN": &c.issuer, "LLM_BASE_URL": &c.base, "LLM_API_KEY": &c.apiKey, "LLM_MODEL": &c.model, "DATABASE_URL": &c.dsn} {
		*dst = strings.TrimSpace(os.Getenv(name))
		if *dst == "" {
			return c, fmt.Errorf("missing %s", name)
		}
	}
	for _, raw := range []string{c.public, c.issuer} {
		if !validOrigin(raw) {
			return c, errors.New("origins must use HTTPS without path or trailing slash")
		}
	}
	key, err := base64.StdEncoding.DecodeString(os.Getenv("STATE_KEY"))
	if err != nil || len(key) != 32 {
		return c, errors.New("STATE_KEY must encode 32 bytes as base64")
	}
	c.key = key
	c.addr = os.Getenv("LISTEN_ADDR")
	if c.addr == "" {
		c.addr = "127.0.0.1:8081"
	}
	return c, nil
}

// A bounded set of serial queues preserves chat order and applies backpressure.

func workers(ctx context.Context, handle func(context.Context, telegram.Event)) (func(context.Context, telegram.Event), func()) {
	var queues [8]chan telegram.Event
	var wg sync.WaitGroup
	for i := range queues {
		q := make(chan telegram.Event, 16)
		queues[i] = q
		wg.Go(func() {
			for e := range q {
				if ctx.Err() != nil {
					return
				}
				handle(ctx, e)
			}
		})
	}
	return func(ctx context.Context, e telegram.Event) {
			select {
			case queues[uint64(e.User)%uint64(len(queues))] <- e:
			case <-ctx.Done():
			}
		}, func() {
			for _, q := range queues {
				close(q)
			}
			wg.Wait()
		}
}

func run(ctx context.Context, c config) error {
	api, err := tentura.New(c.issuer, c.public+app.ClientPath, c.public+app.CallbackPath)
	if err != nil {
		return err
	}
	model, err := agent.New(c.base, c.apiKey, c.model)
	if err != nil {
		return err
	}
	bot, err := telegram.New(c.bot)
	if err != nil {
		return err
	}
	username, err := bot.Username(ctx)
	if err != nil {
		return err
	}
	return runConnected(ctx, c, bot, username, api, model)
}

func runConnected(ctx context.Context, c config, bot *telegram.Bot, username string, api *tentura.Client, model *agent.Agent) error {
	db, err := store.Open(ctx, c.dsn, c.key)
	if err != nil {
		return errors.New("database startup failed")
	}
	defer db.Close()
	a := app.New(db, bot, api, model, c.public, c.issuer, username)
	listener, err := net.Listen("tcp", c.addr)
	if err != nil {
		return errors.New("cannot bind LISTEN_ADDR")
	}
	return serve(ctx, listener, a, bot)
}

type poller interface {
	Run(context.Context, func(context.Context, telegram.Event))
}

func serve(parent context.Context, listener net.Listener, a *app.App, bot poller) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	srv := &http.Server{Handler: a.HTTP(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(listener); cancel() }()
	enqueue, wait := workers(ctx, a.Handle)
	slog.Info("assistant started")
	bot.Run(ctx, enqueue)
	wait()
	_ = srv.Close()
	if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
		return errors.New("HTTP listener stopped")
	}
	return nil
}

func start() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := load()
	if err != nil {
		return err
	}
	return run(ctx, c)
}

func main() {
	if err := start(); err != nil {
		slog.Error("startup failed", "reason", err)
		os.Exit(1)
	}
}
