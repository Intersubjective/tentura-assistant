package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"net/http"
	"strings"
	"testing"
)

func TestSelectOnlyGrantedReads(t *testing.T) {
	var tools []*catalog.Tool
	if err := json.Unmarshal([]byte(`[
 {"name":"tentura_stats","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object","properties":{"size":{"type":"integer","maximum":4}},"required":["size"],"additionalProperties":false}},
 {"name":"tentura_delete","annotations":{"readOnlyHint":false},"inputSchema":{"type":"object"}}]`), &tools); err != nil {
		t.Fatal(err)
	}
	list, err := catalog.New(tools)
	if err != nil {
		t.Fatal(err)
	}
	steps := 0
	a := localAgent(t, func(w http.ResponseWriter, r *http.Request) {
		q := readWire(t, r)
		raw, _ := json.Marshal(q.Tools)
		if strings.Contains(string(raw), "delete") || strings.Contains(string(raw), "tentura_stats") != (steps > 0) {
			t.Error(string(raw))
		}
		w.Header().Set("Content-Type", "application/json")
		steps++
		switch steps {
		case 1:
			fmt.Fprint(w, completion("", call("load_tools", `{"names":["stats"]}`)))
		case 2, 3:
			fmt.Fprint(w, completion("", call("tentura_stats", `{"size":3}`)))
		default:
			fmt.Fprint(w, completion("done"))
		}
	})
	ctx := WithCatalog(t.Context(), list)
	reads := 0
	_, err = a.Ask(ctx, nil, nil, "stats", func(_ context.Context, name string, args map[string]any) (json.RawMessage, error) {
		reads++
		if name != "tentura_stats" || args["size"] != float64(3) {
			t.Fatal(name, args)
		}
		return json.RawMessage(`{}`), nil
	})
	if err != nil || reads != 1 {
		t.Fatal(err, reads)
	}
	view := a.withCatalog(list)
	if _, err = view.gate("tentura_stats", `{"size":1}`); err == nil {
		t.Fatal("not selected")
	}
	view.selection.load([]string{"tentura_stats"})
	for _, raw := range []string{`{}`, `{"size":3,"user":1}`, `{"size":7}`, `{"size":"1"}`, `{"size":2,"size":3}`} {
		if _, err = view.gate("tentura_stats", raw); err == nil {
			t.Error(raw)
		}
	}
}
