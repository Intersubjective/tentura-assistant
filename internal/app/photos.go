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
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

// Only Telegram references enter encrypted chat state. A new album invalidates
// the previous selection and any outstanding approval in this private chat.
type album struct {
	IDs     []string
	Expires time.Time
}

// Check both operations before offering even a private upload, so that no
// orphan files are staged. The server marks append destructive because it can
// replace the cover; it is still offered, since it runs only after the user
// presses the approval button and keeps existing photos.
func (t *turn) photosAllowed() bool {
	if t.list == nil {
		return true
	}
	stage, add := t.list["tentura_request_media_stage"], t.list["tentura_request_media_append"]
	return stage != nil && !stage.Annotations.ReadOnly && !stage.Annotations.Destructive &&
		(stage.Kind == "private" || stage.Kind == "outward") &&
		add != nil && !add.Annotations.ReadOnly
}

func (t *turn) receivePhotos(ids []string, caption string) error {
	if t.Token.Access == "" {
		return t.start()
	}
	t.Pending = nil
	t.Photos = nil
	if err := t.ensureAccess(t.ctx); err != nil {
		return err
	}
	if err := t.loadCatalog(t.ctx); err != nil {
		return err
	}
	if !t.photosAllowed() {
		if err := t.save(); err != nil {
			return err
		}
		return t.useApp()
	}
	if len(ids) > 0 && len(ids) <= 10 && !slices.Contains(ids, "") {
		t.Photos = &album{IDs: ids, Expires: time.Now().Add(10 * time.Minute)}
	}
	if err := t.save(); err != nil {
		return err
	}
	if t.Photos == nil {
		return t.say(t.tr("Send 1–10 Telegram photos.", "Пришлите от 1 до 10 фотографий в Telegram."))
	}
	if caption == "" {
		return t.say(fmt.Sprintf(t.tr("Received %d photo(s). Which Request should I add them to? You can choose a cover by number. Send instructions within 10 minutes.", "Получено фото: %d. К какому запросу их добавить? Можно выбрать обложку по номеру. Пришлите инструкции в течение 10 минут."), len(ids)))
	}
	return t.ask(caption)
}

func (t *turn) offerPhotos(p agent.Proposal) error {
	if !t.photosAllowed() {
		return t.useApp()
	}
	a := t.Photos
	if a == nil || !time.Now().Before(a.Expires) || p.Cover < 0 || p.Cover > len(a.IDs) {
		return t.say(t.tr("Send your photos again and choose a cover by number.", "Пришлите фотографии заново и выберите обложку по номеру."))
	}
	title, err := t.photoTarget(p.RequestID, len(a.IDs))
	if err != nil {
		return err
	}
	if title == "" {
		return t.say(t.tr(photoUnavailable, "Проверьте запрос и свободное место в Tentura. Добавлять фотографии можно только в свои запросы, всего до 10 снимков."))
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
	if t.list != nil && !t.list["tentura_request_state"].Read() {
		return "", tentura.ErrUnauthorized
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

func (p *approval) photoPrompt(l language) (string, string, string) {
	title, label := l.tr("Attach staged photos to this Request?", "Прикрепить загруженные фото к запросу?"), l.tr("Attach photos", "Прикрепить фото")
	count := len(p.Files) + len(p.Staged)
	if len(p.Files) > 0 {
		title = fmt.Sprintf(l.tr("Upload photo #%d privately? Attachment requires separate approval.", "Загрузить фото №%d в личное хранилище? Прикрепление подтвердите отдельно."), len(p.Staged)+1)
		label = l.tr("Upload photo", "Загрузить фото")
	}
	if p.Confirmation != "" {
		title, label = l.tr("Confirm attachment? Tentura says: "+p.Warning, "Tentura просит ещё раз подтвердить добавление фотографий."), l.tr("Confirm attachment", "Подтвердить добавление")
		count = len(p.Staged)
	}
	cover := l.tr("Keep the current cover, or use #1 if there is none.", "Оставить текущую обложку или взять первое фото, если её нет.")
	if p.Proposal.Cover != 0 {
		cover = fmt.Sprintf(l.tr("New cover: photo #%d.", "Новая обложка: фото №%d."), p.Proposal.Cover)
	}
	return title, label, fmt.Sprintf(l.tr("%q\nAdd %d photo(s) in Telegram order. Keep existing photos. %s", "«%s»\nДобавить фото: %d, в порядке отправки. Существующие фото останутся. %s"), p.Proposal.Title, count, cover)
}

type downloader interface {
	DownloadPhoto(context.Context, string) ([]byte, error)
}

func (t *turn) appendPhotos(p *approval) error {
	if !t.photosAllowed() {
		return t.useApp()
	}
	title, err := t.photoTarget(p.RequestID, len(p.Files)+len(p.Staged))
	if err != nil {
		return err
	}
	if title == "" || title != p.Proposal.Title {
		return t.say(t.tr(photoUnavailable, "Проверьте запрос и свободное место в Tentura. Добавлять фотографии можно только в свои запросы, всего до 10 снимков."))
	}
	if len(p.Files) > 0 {
		id, err := t.stagePhoto(p.RequestID, p.Files[0], len(p.Staged)+1)
		if err != nil {
			return err
		}
		if id == "" || slices.Contains(p.Staged, id) {
			return t.say(t.tr("Upload stopped. No photos attached. Check private uploads and available space in Tentura.", "Загрузка остановлена. Фото не прикреплены. Проверьте личные загрузки и свободное место в Tentura."))
		}
		p.Staged = append(p.Staged, id)
		p.Files = p.Files[1:]
		return t.prompt(*p)
	}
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
		return t.say(t.tr("Attachment not confirmed. Check the Request in Tentura.", "Добавление фото не подтверждено. Проверьте запрос в Tentura."))
	}
	if err := t.say(fmt.Sprintf(t.tr("Added %d photo(s) to %q.", "Добавлено фото: %d. Запрос «%s»."), len(p.Staged), p.Proposal.Title)); err != nil {
		return err
	}
	return t.followUp(fmt.Sprintf("added %d photo(s) to the Request %q, request_id %s", len(p.Staged), p.Proposal.Title, p.RequestID))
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
