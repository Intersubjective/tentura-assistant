package app

import (
	"slices"
	"strings"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
)

// Only retain typed identifiers and short labels, never whole results. A hint
// for the next read is not proof of identity for a write preview (t.names).
const maxReferences = 12

func (t *turn) reference(kind, id, label string, shown bool) {
	if id == "" || len(id) > 128 {
		return
	}
	words := strings.Fields(label)
	text := []rune(strings.Join(words[:min(10, len(words))], " "))
	r := agent.Reference{Kind: kind, ID: id, Label: string(text[:min(96, len(text))]), Last: shown}
	for i, old := range t.Recent {
		if shown {
			t.Recent[i].Last = false
		}
		if old.ID == id && old.Kind == kind {
			if r.Label == "" {
				r.Label = old.Label
			}
			r.Last = r.Last || old.Last
		}
	}
	t.Recent = slices.DeleteFunc(t.Recent, func(x agent.Reference) bool { return x.Kind == kind && x.ID == id })
	if len(t.Recent) >= maxReferences {
		i := 0
		if t.Recent[0].Last {
			i++
		}
		t.Recent = slices.Delete(t.Recent, i, i+1)
	}
	t.Recent = append(t.Recent, r)
}

func (t *turn) indexResults(name string, data any) {
	obj, _ := data.(map[string]any)
	if obj == nil || display(obj["code"]) != "" {
		return
	}
	add := func(kind string, m map[string]any, detail bool) {
		if m["hidden"] == true {
			return
		}
		id, _ := m["id"].(string)
		label := display(m["title"])
		switch kind {
		case "post":
			id, _ = m["post_id"].(string)
			label = display(m["rootExcerpt"])
		case "person":
			label = display(m["displayName"])
		}
		t.reference(kind, id, label, detail)
	}
	rows := func(kind, field string) {
		items, _ := obj[field].([]any)
		for _, item := range items {
			m, _ := item.(map[string]any)
			add(kind, m, false)
		}
	}
	switch name {
	case "tentura_post_list":
		rows("post", "items")
	case "tentura_post_get":
		add("post", obj, true)
	case "tentura_request_get":
		add("request", obj, true)
	case "tentura_person_get":
		add("person", obj, true)
	case "tentura_request_search", "tentura_requests_list":
		rows("request", "items")
	case "tentura_people_list":
		rows("person", "people")
	case "tentura_post_recipients":
		rows("person", "items")
	case "tentura_field_search":
		rows("person", "people")
		rows("request", "requests")
	}
}

func (t *turn) focusReply(text string, p *agent.Proposal) {
	var target agent.Reference
	for _, r := range t.Recent {
		if p != nil {
			if r.ID == p.RequestID || r.ID == p.Args[r.Kind+"_id"] || r.ID == p.Args["target_id"] {
				target = r
				break
			}
		} else if r.Label != "" && strings.Contains(strings.ToLower(text), strings.ToLower(r.Label)) {
			target = r
		}
	}
	if target.ID != "" {
		t.reference(target.Kind, target.ID, target.Label, true)
	}
}
