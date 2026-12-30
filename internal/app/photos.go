package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
)

// Only Telegram references enter encrypted chat state. A new album invalidates
// the previous selection and any outstanding approval in this private chat.
type album struct {
	IDs     []string
	Expires time.Time
}

func (t *turn) receivePhotos(ids []string, caption string) error {
	if t.Token.Access == "" {
		return t.start()
	}
	t.Pending = nil
	t.Photos = nil
	if len(ids) > 0 && len(ids) <= 10 && !slices.Contains(ids, "") {
		t.Photos = &album{IDs: ids, Expires: time.Now().Add(10 * time.Minute)}
	}
	if err := t.save(); err != nil {
		return err
	}
	if t.Photos == nil {
		return t.say("Send 1–10 Telegram photos.")
	}
	if caption == "" {
		return t.say(fmt.Sprintf("Received %d photo(s). Which Request should I add them to? You can choose a cover by number. Send instructions within 10 minutes.", len(ids)))
	}
	return t.ask(caption)
}

func (t *turn) offerPhotos(p agent.Proposal) error {
	a := t.Photos
	if a == nil || !time.Now().Before(a.Expires) || p.Cover < 0 || p.Cover > len(a.IDs) {
		return t.say("Send your photos again and choose a cover by number.")
	}
	title, err := t.photoTarget(p.RequestID, len(a.IDs))
	if err != nil {
		return err
	}
	if title == "" {
		return t.say(photoUnavailable)
	}
	p.Title = title
	t.Photos = nil
	return t.prompt(approval{Proposal: p, RequestID: p.RequestID, Files: a.IDs})
}

const photoUnavailable = "Check the Request and available space in Tentura. You can only add photos to your own Requests, up to 10 photos total."

func (t *turn) photoTarget(id string, n int) (string, error) {
	raw, err := t.read(t.ctx, "tentura_request_get", map[string]any{"request_id": id})
	if err != nil {
		return "", err
	}
	var target struct {
		ID    string
		Title authoredText
	}
	if json.Unmarshal(raw, &target) != nil || target.ID != id || target.Title.By != "self" || target.Title.Truncated || target.Title.Text == "" {
		return "", nil
	}
	raw, err = t.call(t.ctx, "tentura_request_state", map[string]any{"request_id": id, "expand": []string{"media"}, "media_limit": 10})
	if err != nil {
		return "", err
	}
	if !hasRoom(raw, id, n) {
		return "", nil
	}
	return target.Title.Text, nil
}

func hasRoom(raw json.RawMessage, id string, n int) bool {
	var current struct {
		ID       string
		Relation struct{ AccessReasons []string }
		Media    struct {
			Items           []json.RawMessage
			NextCursor      *string
			CanAppendPhotos bool
		}
	}
	if json.Unmarshal(raw, &current) != nil || current.ID != id || !slices.Contains(current.Relation.AccessReasons, "author") {
		return false
	}
	media := current.Media
	if !media.CanAppendPhotos || media.Items == nil || media.NextCursor != nil || len(media.Items)+n > 10 {
		return false
	}
	return true
}

func (p *approval) photoPrompt() (string, string, string) {
	title, label := "Upload and attach photos to this Request?", "Upload photos"
	count := len(p.Files)
	if p.Confirmation != "" {
		title, label = "Confirm attachment? Tentura says: "+p.Warning, "Confirm attachment"
		count = len(p.Staged)
	}
	cover := "Keep the current cover, or use #1 if there is none."
	if p.Proposal.Cover != 0 {
		cover = fmt.Sprintf("New cover: photo #%d.", p.Proposal.Cover)
	}
	return title, label, fmt.Sprintf("%q (%s)\nAdd %d photo(s) in Telegram order. Keep existing photos. %s", p.Proposal.Title, p.RequestID, count, cover)
}

type downloader interface {
	DownloadPhoto(context.Context, string) ([]byte, error)
}

func (t *turn) appendPhotos(p *approval) error {
	title, err := t.photoTarget(p.RequestID, len(p.Files)+len(p.Staged))
	if err != nil {
		return err
	}
	if title == "" || title != p.Proposal.Title {
		return t.say(photoUnavailable)
	}
	for i, file := range p.Files {
		id, err := t.stagePhoto(p.RequestID, file, i+1)
		if err != nil {
			return err
		}
		if id == "" || slices.Contains(p.Staged, id) {
			return t.say("Upload stopped. No photos attached. Check private uploads and available space in Tentura.")
		}
		p.Staged = append(p.Staged, id)
	}
	p.Files = nil
	return t.attachStaged(p)
}

func (t *turn) attachStaged(p *approval) error {
	args := map[string]any{"operation_id": p.Nonce, "request_id": p.RequestID, "image_ids": p.Staged}
	if p.Proposal.Cover > 0 {
		args["cover_image_id"] = p.Staged[p.Proposal.Cover-1]
	}
	if p.Confirmation != "" {
		args["operation_id"] = p.Confirmation
		args["confirm"] = true
	}
	r, err := t.write("tentura_request_media_append", args)
	if err != nil {
		return err
	}
	if r.Code == "confirmation_required" && r.Operation != "" && p.Confirmation == "" {
		p.Warning, p.Confirmation = r.Summary, r.Operation
		return t.prompt(*p)
	}
	if r.Code != "" || r.ID != p.RequestID {
		return t.say("Attachment not confirmed. Check the Request in Tentura.")
	}
	return t.say(fmt.Sprintf("Added %d photo(s) to %q.", len(p.Staged), p.Proposal.Title))
}

func (t *turn) stagePhoto(request, file string, number int) (string, error) {
	bot, ok := t.bot.(downloader)
	if !ok {
		return "", nil
	}
	data, err := bot.DownloadPhoto(t.ctx, file)
	if err != nil {
		return "", err
	}
	raw, err := t.call(t.ctx, "tentura_request_media_stage", map[string]any{
		"request_id": request, "operation_id": rand.Text(),
		"file": map[string]any{"name": fmt.Sprintf("photo-%d.jpg", number), "mime_type": "image/jpeg", "base64": base64.StdEncoding.EncodeToString(data)},
	})
	if err != nil {
		return "", err
	}
	var result struct {
		ID    string `json:"request_id"`
		Image string `json:"image_id"`
		Code  string
	}
	if json.Unmarshal(raw, &result) != nil || result.Code != "" || result.ID != request {
		return "", nil
	}
	return result.Image, nil
}
