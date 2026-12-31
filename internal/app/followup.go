package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
)

// A turn can only propose one change. After the user approves it, the model is
// asked again with the original task, so that requests needing several changes
// (create, then add a photo) continue instead of stopping after the first.
const (
	maxFollowUps  = 4
	maxTaskBytes  = 3000
	followUpDone  = "DONE"
	followUpInput = `[Application note, not a user message] The user approved one step and it succeeded: %s
The user's original request was: %q
If that request still needs another change, propose exactly the next one now, reading whatever IDs you need first. Never repeat a step that already succeeded. If nothing remains, answer exactly DONE.`
)

// The history notes below look like replies, and a model can copy one instead
// of calling the tool: the user then reads the note and gets no button.
const (
	proposedNote = "[Proposed, waiting for the user's approval: "
	doneNote     = "[Done: "
)

func copiedNote(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, proposedNote) || strings.HasPrefix(text, doneNote)
}

func withoutNotes(history []agent.Message) []agent.Message {
	var clean []agent.Message
	for _, m := range history {
		if m.Role != "assistant" || !copiedNote(m.Content) {
			clean = append(clean, m)
		}
	}
	return clean
}

// askModel is Ask that never returns a copied note: omit internal notes even on the first attempt.
func (t *turn) askModel(ctx context.Context, input string) (agent.Reply, error) {
	ctx = agent.WithRecent(ctx, slices.Clone(t.Recent))
	reply, err := t.model.Ask(ctx, withoutNotes(t.History), t.Memories, input, t.modelRead)
	if err == nil {
		reply.Text = t.plainReply(reply.Text)
		t.focusReply(reply.Text, reply.Proposal)
	}
	if err == nil && reply.Proposal == nil && copiedNote(reply.Text) {
		reply.Text = t.language.tr("I could not prepare that action. Please repeat the request.", "Не получилось подготовить действие. Повторите, пожалуйста, просьбу.")
	}
	return reply, err
}

func (t *turn) remember(user, assistant string) {
	t.History = append(t.History, agent.Message{Role: "user", Content: user}, agent.Message{Role: "assistant", Content: assistant})
	if n := len(t.History); n > 16 {
		t.History = t.History[n-16:]
	}
}

// startTask records the request behind a proposal, which otherwise would be
// missing from the conversation history.
func (t *turn) startTask(text string, p agent.Proposal) {
	if len(text) > maxTaskBytes {
		text = strings.ToValidUTF8(text[:maxTaskBytes], "")
	}
	t.Task, t.Steps = text, 0
	what := strings.TrimSpace(p.Kind + " " + p.Title + " " + p.Content)
	t.remember(text, proposedNote+what+"]")
}

// followUp runs after an approved change succeeded. Its failures are silent:
// the change is done and was already reported.
func (t *turn) followUp(done string) error {
	t.remember("[approved]", doneNote+done+"]")
	if t.Task == "" || t.Steps >= maxFollowUps {
		t.Task = ""
		return t.save()
	}
	t.Steps++
	ctx := agent.WithRussian(t.ctx, bool(t.language))
	if t.list != nil {
		ctx = agent.WithCatalog(ctx, t.list)
	}
	if t.Photos != nil {
		t.Photos.Expires = time.Now().Add(10 * time.Minute)
		ctx = agent.WithPhotos(ctx, len(t.Photos.IDs))
	}
	if err := t.save(); err != nil {
		return err
	}
	// The change is done: do not keep the user waiting on a slow model.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	reply, err := t.askModel(ctx, fmt.Sprintf(followUpInput, done, t.Task))
	if err != nil {
		return nil
	}
	if reply.Proposal != nil {
		return t.offer(*reply.Proposal)
	}
	t.Task = ""
	if err := t.save(); err != nil {
		return err
	}
	if text := strings.TrimSpace(reply.Text); text != "" && !strings.Contains(text, followUpDone) {
		return t.say(text)
	}
	return nil
}
