package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	_ "image/png"
	"regexp"
	"slices"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

const (
	maxCards          = 5
	maxCardImageBytes = 10 << 20
	maxCardPixels     = 25_000_000
	cardTimeBudget    = 8 * time.Second
)

type requestCard struct{ id, title string }

// cards belongs to a single turn, not persisted history or model context.
type cards []requestCard

type searchHit struct {
	ID     string
	Title  authoredText
	Hidden bool
}

func searchHits(name string, raw json.RawMessage) []searchHit {
	var envelope struct {
		Requests []searchHit `json:"requests"`
		Items    []searchHit `json:"items"`
		Code     string      `json:"code"`
	}
	if name != "tentura_field_search" && name != "tentura_request_search" {
		return nil
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Code != "" {
		return nil
	}
	results := envelope.Requests
	if name == "tentura_request_search" {
		results = envelope.Items
	}
	return results
}

func (c *cards) collect(name string, raw json.RawMessage) {
	for _, r := range searchHits(name, raw) {
		if len(*c) >= maxCards {
			return
		}
		if r.Hidden || strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Title.Text) == "" {
			continue
		}
		if slices.ContainsFunc(*c, func(x requestCard) bool { return x.id == r.ID }) {
			continue
		}
		*c = append(*c, requestCard{id: r.ID, title: r.Title.Text})
	}
}

// sendCards is optional enrichment after the text reply succeeds. Every fetch
// and send shares one deadline, and neither operation is retried.
func (t *turn) sendCards(reply string) {
	bot, ok := t.bot.(interface {
		SendPhoto(context.Context, int64, []byte, string) error
	})
	if !ok || len(t.cards) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(t.ctx, cardTimeBudget)
	defer cancel()
	for _, card := range t.cards {
		// Search can return unrelated hits. Require a whole title in the
		// delivered answer, not just a substring of a different word.
		if !regexp.MustCompile(`(?i)(^|[^\pL\pN])` + regexp.QuoteMeta(card.title) + `($|[^\pL\pN])`).MatchString(reply) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		raw, err := t.call(ctx, "tentura_request_cover", map[string]any{"request_id": card.id})
		if err != nil || ctx.Err() != nil {
			continue
		}
		if photo := decodeCover(raw, card.id); photo != nil && ctx.Err() == nil {
			_ = bot.SendPhoto(ctx, t.user, photo, card.title)
		}
	}
}

func decodeCover(raw json.RawMessage, id string) []byte {
	var cover struct {
		ID     string `json:"request_id"`
		Base64 string `json:"base64"`
	}
	// Bound the envelope as well as the decoded bytes before allocating them.
	if len(raw) > base64.StdEncoding.EncodedLen(maxCardImageBytes)+4096 {
		return nil
	}
	if json.Unmarshal(raw, &cover) != nil || cover.ID != id {
		return nil
	}
	if cover.Base64 == "" || len(cover.Base64) > base64.StdEncoding.EncodedLen(maxCardImageBytes) {
		return nil
	}
	data, err := base64.StdEncoding.Strict().DecodeString(cover.Base64)
	if err != nil || len(data) > maxCardImageBytes {
		return nil
	}
	return telegramPhoto(data)
}

// Bound dimensions before allocating pixels. Telegram needs a photo rather
// than a WebP sticker. Also compress large originals to fit our send limit.
func telegramPhoto(data []byte) []byte {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "webp" && format != "jpeg" && format != "png") || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxCardPixels {
		return nil
	}
	return encodePhoto(data, format)
}

func encodePhoto(data []byte, format string) []byte {
	img, actual, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != actual {
		return nil
	}
	if format != "webp" && len(data) <= 5<<20 {
		return data
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, img, nil) != nil || b.Len() > 5<<20 {
		return nil
	}
	return b.Bytes()
}
