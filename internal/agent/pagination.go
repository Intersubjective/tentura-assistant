package agent

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"unicode/utf8"
)

const (
	readPageLimit  = 5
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
