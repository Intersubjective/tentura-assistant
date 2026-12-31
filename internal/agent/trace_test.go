package agent

import (
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestMeasureRequiresDetails(t *testing.T) {
	var out strings.Builder
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	ctx := context.WithValue(t.Context(), stepKey{}, 3)
	t.Setenv("LOG_ERROR_DETAILS", "false")
	Measure(ctx, "model", "chat")()
	if out.Len() != 0 {
		t.Fatal(out.String())
	}
	t.Setenv("LOG_ERROR_DETAILS", "true")
	Measure(ctx, "model", "chat")()
	Measure(ctx, "mcp", "tentura_request_get")()
	for _, want := range []string{"step=3 component=model operation=chat elapsed_ms=", "step=3 component=mcp operation=tentura_request_get elapsed_ms="} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}
