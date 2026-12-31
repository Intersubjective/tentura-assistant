package agent

import (
	"context"
	"log/slog"
	"os"
	"time"
)

// Trace is opt-in and turn-local. Only the QA runner installs it; no chat data
// is sent to logs by this instrumentation.
type Trace struct {
	Proposed []ModelCall `json:"model_calls"`
	Steps    int         `json:"steps"`
	Input    int64       `json:"input_tokens"`
	Output   int64       `json:"output_tokens"`
	Selected [][]string  `json:"selected"`
	Calls    []Call      `json:"calls"`
	Errors   []string    `json:"errors"`
}
type Call struct {
	Name string         `json:"name"`
	Args map[string]any `json:"arguments"`
}
type traceKey struct{}

func WithTrace(ctx context.Context, t *Trace) context.Context {
	return context.WithValue(ctx, traceKey{}, t)
}
func TraceOf(ctx context.Context) *Trace { t, _ := ctx.Value(traceKey{}).(*Trace); return t }

type ModelCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type stepKey struct{}

// Measure returns a completion hook for one upstream call. Calls outside the
// model loop (e.g. discovery or a button press) have step zero. No payloads.
func Measure(ctx context.Context, component, operation string) func() {
	if os.Getenv("LOG_ERROR_DETAILS") != "true" {
		return func() {}
	}
	step, _ := ctx.Value(stepKey{}).(int)
	start := time.Now()
	return func() {
		slog.Info("turn latency", "step", step, "component", component, "operation", operation, "elapsed_ms", time.Since(start).Milliseconds())
	}
}
