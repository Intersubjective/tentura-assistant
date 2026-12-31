package agent

import "context"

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
