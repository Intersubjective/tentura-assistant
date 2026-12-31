package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"strings"
	"unicode/utf8"
)

const (
	readPageLimit = 5
	// Catalogue lists are collected here, without spending model steps.
	listPageLimit  = 25
	maxListPages   = 10
	maxCursorBytes = 512 // Server _cursorId bound; opaque server cursors are ASCII.
)

// pageState belongs only to one Ask. Its arguments are gate-produced, not model
// continuation arguments, and are never handed directly to the read callback.
type pageState struct {
	readName string
	args     map[string]any
	cursor   string
}

// toolEnvelope checks the bounded callback result before decoding or exposing it.
func toolEnvelope(d decision, result json.RawMessage) ([]byte, *pageState, error) {
	if len(result) > maxToolBytes || !utf8.Valid(result) || !json.Valid(result) {
		return nil, nil, errRead
	}
	envelope, next, err := readEnvelope(d, result)
	if err != nil {
		return nil, nil, errRead
	}
	return envelope, next, nil
}

// readEnvelope hides transport cursors from the model while retaining only the
// latest pageable read's server-issued continuation. UseNumber preserves IDs or
// other large JSON numbers when sanitizing the result.
func readEnvelope(d decision, result json.RawMessage) ([]byte, *pageState, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(result))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, nil, errRead
	}
	var page *pageState
	if d.pageable || d.readName == "tentura_field_search" || d.readName == "tentura_request_search" || d.readName == "tentura_inbox" {
		if obj, ok := value.(map[string]any); ok && obj["nextCursor"] != nil {
			cursor, ok := obj["nextCursor"].(string)
			if !ok || strings.TrimSpace(cursor) == "" || len(cursor) > maxCursorBytes {
				return nil, nil, errRead
			}
			page = &pageState{readName: d.readName, args: maps.Clone(d.args), cursor: cursor}
		}
	}
	stripCursors(value)
	// A membership event can include another person's offerNote. Keep the
	// event and author IDs, but never mix that text into the chat transcript.
	if d.readName == "tentura_discussion_read" {
		obj, _ := value.(map[string]any)
		items, _ := obj["items"].([]any)
		for _, item := range items {
			row, _ := item.(map[string]any)
			event, _ := row["event"].(map[string]any)
			payload, _ := event["payload"].(map[string]any)
			delete(payload, "offerNote")
		}
	}
	envelope, err := json.Marshal(struct {
		Untrusted any  `json:"untrusted_tool_result"`
		HasMore   bool `json:"has_more"`
	}{value, page != nil})
	return envelope, page, err
}

// Detail reads can contain nested pages too; none of their cursors are model
// capabilities. Only the top-level cursor of a pageable read is retained above.
func stripCursors(value any) {
	switch v := value.(type) {
	case map[string]any:
		delete(v, "nextCursor")
		delete(v, "cursor")
		for _, item := range v {
			stripCursors(item)
		}
	case []any:
		for _, item := range v {
			stripCursors(item)
		}
	}
}

// collectPages follows the server cursor of a list read and appends the items of
// later pages, while the merged result still fits one tool result. A cursor that
// remains tells readEnvelope to report has_more. Any surprise keeps what is
// already collected.
func collectPages(ctx context.Context, d decision, first json.RawMessage, read readFunc) json.RawMessage {
	merged, ok := decodeObject(first)
	if !ok {
		return first
	}
	result := first
	visited := map[string]bool{}
	for page := 1; page < maxListPages; page++ {
		cursor, _ := merged["nextCursor"].(string)
		if visited[cursor] || strings.TrimSpace(cursor) == "" || len(cursor) > maxCursorBytes {
			break
		}
		visited[cursor] = true
		args := maps.Clone(d.args)
		args["cursor"] = cursor
		raw, err := read(ctx, d.readName, args)
		if err != nil {
			break
		}
		next, ok := decodeObject(raw)
		if !ok {
			break
		}
		combined := maps.Clone(merged)
		delete(combined, "nextCursor")
		if next["nextCursor"] != nil {
			combined["nextCursor"] = next["nextCursor"]
		}
		for key, value := range next {
			items, isList := value.([]any)
			if old, had := combined[key].([]any); isList && had {
				combined[key] = append(append([]any{}, old...), items...)
			}
		}
		encoded, err := json.Marshal(combined)
		// Leave room for the envelope around the merged result.
		if err != nil || len(encoded) > maxToolBytes-1024 {
			break
		}
		merged, result = combined, encoded
	}
	return result
}

func decodeObject(raw json.RawMessage) (map[string]any, bool) {
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if len(raw) > maxToolBytes || decoder.Decode(&object) != nil || object == nil {
		return nil, false
	}
	return object, true
}

// oncePerRead belongs to one Ask (never shared across users or approvals).
// Cache below collection so automatic pages and next_page also share reads.
func oncePerRead(read readFunc) readFunc {
	type key struct{ name, args string }
	type response struct {
		raw json.RawMessage
		err error
	}
	seen := make(map[key]response)
	return func(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(args) // deterministic map order after gate normalization
		if err != nil {
			return nil, errTool
		}
		k := key{name, string(encoded)}
		if r, ok := seen[k]; ok {
			return r.raw, r.err
		}
		raw, err := read(ctx, name, args)
		if len(raw) > maxToolBytes {
			// Preserve the oversized signal for the smaller-page fallback, not the payload.
			seen[k] = response{make(json.RawMessage, maxToolBytes+1), err}
		} else {
			seen[k] = response{bytes.Clone(raw), err}
		}
		return raw, err
	}
}
