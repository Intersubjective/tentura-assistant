package app

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
)

var entireNetwork = regexp.MustCompile(`(?i)(?:вс(?:е|ё|ю)[мйх]?\s+(?:(?:мо[еёийю]+|доступн[а-я]+|мне)\s+){0,3}(?:сет|контакт|адресат|получател)|whole network)`)

// MCP request_share rejects Posts. A repeat post_publish returns success
// with performed_count=0; don't offer that as a way to send a second time.
func (t *turn) publishedPost() string {
	return t.tr("I can't forward a published Post here. Please use Tentura. Nothing was sent.", "Переслать уже опубликованный пост через бота нельзя. Это можно сделать в приложении Tentura. Ничего не отправлено.")
}

func (t *turn) checkPost(p *agent.Proposal) (string, error) {
	id, _ := p.Args["post_id"].(string)
	if p.Tool == "tentura_request_share" {
		id, _ = p.Args["request_id"].(string)
	}
	if id == "" {
		return "", nil
	}
	for _, r := range t.Recent {
		if p.Tool == "tentura_request_share" && r.Kind == "post" && r.ID == id {
			return t.publishedPost(), nil
		}
	}
	if p.Tool != "tentura_post_publish" {
		return "", nil
	}
	failed := t.tr("I couldn't verify the Post or the recipients. Nothing was sent.", "Не удалось проверить пост или список получателей. Ничего не отправлено.")
	raw, err := t.modelRead(t.ctx, "tentura_post_get", map[string]any{"post_id": id})
	if err != nil {
		return "", err
	}
	var post struct {
		ID     string `json:"post_id"`
		Status *int
	}
	if json.Unmarshal(raw, &post) != nil || post.ID != id || post.Status == nil {
		return failed, nil
	}
	if *post.Status != 3 {
		return t.publishedPost(), nil
	}
	// Only a draft saved by this bot can stand in for a missing server excerpt.
	if _, ok := t.names[id]; !ok && t.Draft.ID == id {
		t.names[id] = t.Draft.Label
	}
	args := map[string]any{"post_id": id, "limit": 25}

	eligible := map[string]bool{}
	for page := 0; ; page++ {
		if page >= 10 {
			return failed, nil
		}
		raw, err = t.modelRead(t.ctx, "tentura_post_recipients", args)
		if err != nil {
			return "", err
		}
		var list struct {
			Items      []struct{ ID string }
			NextCursor string
		}
		if json.Unmarshal(raw, &list) != nil || list.Items == nil {
			return failed, nil
		}
		for _, person := range list.Items {
			if person.ID != "" && !eligible[person.ID] {
				eligible[person.ID] = true
			}
		}
		if list.NextCursor == "" {
			break
		}
		args["cursor"] = list.NextCursor
	}
	ids, _ := p.Args["recipient_ids"].([]any)
	for _, item := range ids {
		key, _ := item.(string)
		if !eligible[key] {
			return failed, nil
		}
		delete(eligible, key)
	}
	// Do not widen a proposal. If the requested audience and the preview
	// disagree, ask for clarification instead of sending a partial broadcast.
	if entireNetwork.MatchString(t.Task) && (len(ids) == 0 || len(eligible) != 0) {
		return failed, nil
	}
	if len(ids) == 0 && strings.Contains(strings.ToLower(t.Task), "для ") {
		return failed, nil
	}
	return "", nil
}
