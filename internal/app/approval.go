package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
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
	case "mcp":
		return t.offerAction(p)
	case "append_photos":
		return t.offerPhotos(p)
	case "remember":
		if len(t.Memories) >= 16 {
			return t.say(t.tr("Memory full. Use /memory and /forget N to make room.", "Память заполнена. Освободите место с помощью /memory и /forget N."))
		}
		if strings.TrimSpace(p.Content) == "" || len(p.Content) > 1024 {
			return t.say(t.tr("Please provide a shorter fact to remember.", "Сократите текст, который нужно запомнить."))
		}
	case "draft_request":
		p.Title = strings.TrimSpace(p.Title)
		p.Description = strings.TrimSpace(p.Description)
		if !validDraft(p) {
			return t.say(t.tr("Use a title of 3–60 characters and a description up to 2048 characters.", "Заголовок должен содержать 3–60 символов, описание — до 2048."))
		}
		// A draft is private and editable: save it at once. Publication
		// still needs its own approval.
		t.Pending = nil
		if err := t.save(); err != nil {
			return err
		}
		if err := t.ensureAccess(t.ctx); err != nil {
			return err
		}
		return t.draft(&approval{Proposal: p, Nonce: rand.Text()})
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
	title, label, body := p.preview(t.language)
	return t.say(title+"\n\n"+body, telegram.Button{Label: label, Data: "yes:" + p.Nonce}, telegram.Button{Label: t.tr("Cancel", "Отмена"), Data: "no:" + p.Nonce})
}

func (p *approval) preview(l language) (string, string, string) {
	if p.Proposal.Kind == "mcp" {
		heading := l.tr("Confirm one change?", "Подтвердить одно действие?")
		if p.Confirmation != "" {
			heading = l.tr("Tentura asks for an additional confirmation. Check the details before proceeding.", "Tentura просит дополнительное подтверждение. Проверьте данные перед продолжением.")
		}
		return heading, l.tr("Confirm", "Подтвердить"), p.Proposal.Title + "\n" + p.Proposal.Description
	}
	if p.Proposal.Kind == "append_photos" {
		return p.photoPrompt(l)
	}
	if p.Proposal.Kind == "remember" {
		return l.tr("Remember this fact?", "Запомнить этот факт?"), l.tr("Remember", "Запомнить"), p.Proposal.Content
	}
	body := p.Proposal.Title + "\n\n" + p.Proposal.Description
	if p.Confirmation != "" {
		return l.tr("Confirm publication of this draft?\nTentura says: "+p.Warning, "Подтвердить публикацию? Проверьте текст: он может содержать контактные данные."), l.tr("Confirm publication", "Подтвердить публикацию"), body
	}
	if p.RequestID != "" {
		return l.tr("Publish the current version of draft in Tentura? Concurrent edits may be included. If you have edited it elsewhere, cancel and review in Tentura.", "Опубликовать текущую версию черновика? Если вы редактировали его в другом месте, отмените действие и проверьте текст в Tentura."), l.tr("Publish current draft", "Опубликовать"), body
	}
	return l.tr("Save this private Request draft?", "Сохранить личный черновик запроса?"), l.tr("Save draft", "Сохранить черновик"), body
}

func (p *approval) accepts(choice, key string) bool {
	return p != nil && key == p.Nonce && time.Now().Before(p.Expires) && (choice == "yes" || choice == "no")
}

func (t *turn) decide(data string) error {
	p := t.Pending
	choice, key, _ := strings.Cut(data, ":")
	if t.Token.Access == "" || !p.accepts(choice, key) {
		return t.say(t.tr("This button is no longer active.", "Эта кнопка больше не действует."))
	}
	t.Pending = nil
	if choice == "no" {
		t.Task = ""
		if err := t.save(); err != nil {
			return err
		}
		if p.Proposal.Kind == "append_photos" {
			return t.say(t.tr("Cancelled. No photos attached. Any privately staged uploads remain in Tentura.", "Отменено. Фото не прикреплены. Уже загруженные файлы останутся в личном хранилище Tentura."))
		}
		return t.say(t.tr("Cancelled. Any saved draft remains private.", "Отменено. Сохранённый черновик останется личным."))
	}
	return t.accept(p)
}

func (t *turn) accept(p *approval) error {
	if p.Proposal.Kind != "remember" {
		// Consume the approval durably BEFORE refreshing credentials or calling MCP.
		if err := t.save(); err != nil {
			return err
		}
		if err := t.ensureAccess(t.ctx); err != nil {
			return err
		}
		if err := t.loadCatalog(t.ctx); err != nil {
			return err
		}
	}
	switch p.Proposal.Kind {
	case "mcp":
		return t.executeAction(p)
	case "append_photos":
		return t.appendPhotos(p)
	case "remember":
		t.Memories = append(t.Memories, p.Proposal.Content)
		if err := t.save(); err != nil {
			return err
		}
		return t.say(t.tr("Remembered. Use /memory to review.", "Запомнил. Проверить: /memory."))
	case "draft_request":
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
	PostID    string `json:"post_id"`
	Code      string `json:"code"`
	Operation string `json:"operation_id"`
	Summary   string `json:"summary"`
}

func (t *turn) write(tool string, args map[string]any) (writeResult, error) {
	if t.list != nil && t.list[tool] == nil {
		return writeResult{}, tentura.ErrUnauthorized
	}
	if t.list != nil && tool != "tentura_request_media_append" && !t.list[tool].Allows(args) {
		return writeResult{}, catalog.ErrInvalid
	}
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
		return t.say(t.tr("Tentura did not accept the draft. Check your permissions and text.", "Tentura не приняла черновик. Проверьте права и текст."))
	}
	p.RequestID = r.ID
	t.reference("request", r.ID, p.Proposal.Title, true)
	return t.prompt(*p)
}

func (t *turn) publish(p *approval) error {
	args := map[string]any{"request_id": p.RequestID}
	raw, err := t.read(t.ctx, "tentura_request_get", args)
	if err != nil {
		return err
	}
	if !p.matches(raw) {
		return t.say(t.tr("Could not verify the saved draft against the preview. Please review it in Tentura.", "Не удалось сверить черновик с предпросмотром. Проверьте его в Tentura."))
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
			return t.say(t.tr("Confirmation expired. Review the draft in Tentura.", "Подтверждение устарело. Проверьте черновик в Tentura."))
		}
		p.Confirmation = r.Operation
		p.Warning = r.Summary
		if plainConfirmation(r.Summary) {
			return t.publish(p)
		}
		return t.prompt(*p)
	}
	if r.Code != "" || r.ID != p.RequestID {
		return t.say(t.tr("Publication was not confirmed. Check the draft in Tentura.", "Публикация не подтверждена. Проверьте черновик в Tentura."))
	}
	if err := t.say(t.tr("Published in Tentura. Request ID: ", "Запрос опубликован в Tentura: ") + r.ID); err != nil {
		return err
	}
	return t.followUp(fmt.Sprintf("published the Request %q, request_id %s", p.Proposal.Title, r.ID))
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
