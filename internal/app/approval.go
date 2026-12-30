package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
)

// The model can only propose content. The server supplies the request ID and
// any confirmation ID. The callback carries neither arguments nor authority.
type approval struct {
	Nonce                            string
	Expires                          time.Time
	Proposal                         agent.Proposal
	Files, Staged                    []string
	RequestID, Confirmation, Warning string
}

func validDraft(p agent.Proposal) bool {
	n := len(utf16.Encode([]rune(p.Title)))
	return n >= 3 && n <= 60 && len(utf16.Encode([]rune(p.Description))) <= 2048
}

func (t *turn) offer(p agent.Proposal) error {
	switch p.Kind {
	case "append_photos":
		return t.offerPhotos(p)
	case "remember":
		if len(t.Memories) >= 16 {
			return t.say("Memory full. Use /memory and /forget N to make room.")
		}
		if strings.TrimSpace(p.Content) == "" || len(p.Content) > 1024 {
			return t.say("Please provide a shorter fact to remember.")
		}
	case "draft_request":
		p.Title = strings.TrimSpace(p.Title)
		p.Description = strings.TrimSpace(p.Description)
		if !validDraft(p) {
			return t.say("Use a title of 3–60 characters and a description up to 2048 characters.")
		}
	default:
		return errors.New("unknown proposal")
	}
	return t.prompt(approval{Proposal: p})
}

func (t *turn) prompt(p approval) error {
	p.Nonce = rand.Text()
	p.Expires = time.Now().Add(10 * time.Minute)
	t.Pending = &p
	if err := t.save(); err != nil {
		return err
	}
	title, label, body := p.preview()
	return t.say(title+"\n\n"+body, telegram.Button{Label: label, Data: "yes:" + p.Nonce}, telegram.Button{Label: "Cancel", Data: "no:" + p.Nonce})
}

func (p *approval) preview() (string, string, string) {
	if p.Proposal.Kind == "append_photos" {
		return p.photoPrompt()
	}
	if p.Proposal.Kind == "remember" {
		return "Remember this fact?", "Remember", p.Proposal.Content
	}
	body := p.Proposal.Title + "\n\n" + p.Proposal.Description
	if p.Confirmation != "" {
		return "Confirm publication of draft " + p.RequestID + "?\nTentura says: " + p.Warning, "Confirm publication", body
	}
	if p.RequestID != "" {
		return "Publish the current version of draft " + p.RequestID + " in Tentura? Concurrent edits may be included. If you have edited it elsewhere, cancel and review in Tentura.", "Publish current draft", body
	}
	return "Save this private Request draft?", "Save draft", body
}

func (p *approval) accepts(choice, key string) bool {
	return p != nil && key == p.Nonce && time.Now().Before(p.Expires) && (choice == "yes" || choice == "no")
}

func (t *turn) decide(data string) error {
	p := t.Pending
	choice, key, _ := strings.Cut(data, ":")
	if t.Token.Access == "" || !p.accepts(choice, key) {
		return t.say("This button is no longer active.")
	}
	t.Pending = nil
	if choice == "no" {
		if err := t.save(); err != nil {
			return err
		}
		if p.Proposal.Kind == "append_photos" {
			return t.say("Cancelled. No photos attached. Any privately staged uploads remain in Tentura.")
		}
		return t.say("Cancelled. Any saved draft remains private.")
	}
	return t.accept(p)
}

func (t *turn) accept(p *approval) error {
	switch p.Proposal.Kind {
	case "append_photos":
		if err := t.save(); err != nil {
			return err
		}
		return t.appendPhotos(p)
	case "remember":
		t.Memories = append(t.Memories, p.Proposal.Content)
		if err := t.save(); err != nil {
			return err
		}
		return t.say("Remembered. Use /memory to review.")
	case "draft_request":
		// Consume the button before the network call. Ambiguous failures require
		// inspection in Tentura. Never replay a possibly committed external write.
		if err := t.save(); err != nil {
			return err
		}
		if p.RequestID == "" {
			return t.draft(p)
		}
		return t.publish(p)
	default:
		return errors.New("invalid approval")
	}
}

type writeResult struct {
	ID        string `json:"request_id"`
	Code      string `json:"code"`
	Operation string `json:"operation_id"`
	Summary   string `json:"summary"`
}

func (t *turn) write(tool string, args map[string]any) (writeResult, error) {
	raw, err := t.call(t.ctx, tool, args)
	var r writeResult
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	return r, err
}

func (t *turn) draft(p *approval) error {
	r, err := t.write("tentura_request_draft", map[string]any{"title": p.Proposal.Title, "description": p.Proposal.Description, "operation_id": p.Nonce})
	if err != nil {
		return err
	}
	if r.Code != "" || r.ID == "" {
		return t.say("Tentura did not accept the draft. Check your permissions and text.")
	}
	p.RequestID = r.ID
	return t.prompt(*p)
}

func (t *turn) publish(p *approval) error {
	args := map[string]any{"request_id": p.RequestID}
	raw, err := t.read(t.ctx, "tentura_request_get", args)
	if err != nil {
		return err
	}
	if !p.matches(raw) {
		return t.say("Could not verify the saved draft against the preview. Please review it in Tentura.")
	}
	args["operation_id"] = p.Nonce
	if p.Confirmation != "" {
		args["confirm"] = true
		args["operation_id"] = p.Confirmation
	}
	r, err := t.write("tentura_request_publish", args)
	if err != nil {
		return err
	}
	return t.publicationResult(p, r)
}

func (t *turn) publicationResult(p *approval, r writeResult) error {
	if r.Code == "confirmation_required" {
		if p.Confirmation != "" || r.Operation == "" {
			return t.say("Confirmation expired. Review the draft in Tentura.")
		}
		p.Confirmation = r.Operation
		p.Warning = r.Summary
		return t.prompt(*p)
	}
	if r.Code != "" || r.ID != p.RequestID {
		return t.say("Publication was not confirmed. Check the draft in Tentura.")
	}
	return t.say("Published in Tentura. Request ID: " + r.ID)
}

type authoredText struct {
	Text, By  string
	Truncated bool
}

func (a authoredText) matches(text string) bool {
	return a.By == "self" && !a.Truncated && a.Text == text
}

// MCP returns sanitized text. This catches ordinary edits but the API accepts
// only a draft ID, so approval explicitly covers the current server version.
func (p *approval) matches(raw json.RawMessage) bool {
	var draft struct {
		ID                 string
		Title, Description authoredText
	}
	return json.Unmarshal(raw, &draft) == nil && draft.ID == p.RequestID && draft.Title.matches(p.Proposal.Title) && draft.Description.matches(p.Proposal.Description)
}
