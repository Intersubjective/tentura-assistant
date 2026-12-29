// Package telegram adapts Telegram long polling to ordered private-chat events.
package telegram

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	messageLimit    = 4096 // UTF-16 code units; conservative for Telegram's text limit.
	callbackTimeout = 2 * time.Second
)

// Event contains either plain Text or Callback data, never both. ID is the
// Telegram update ID, not the message ID. User is a verified private-chat sender.
// Telegram delivery is at least once; consumers may deduplicate using ID.
type Event struct {
	ID       int64
	User     int64
	Text     string
	Callback string
}

// Button is an inline keyboard button. Exactly one of Data or URL must be set.
// Data is limited to 64 UTF-8 bytes by Telegram.
type Button struct {
	Label string
	Data  string
	URL   string
}

// Bot receives private-chat events and sends plain-text messages. Construct it
// with New. Send may be called concurrently with Run or other Send calls.
type Bot struct {
	api     *tgbot.Bot
	runGate chan struct{}
	// Only the active Run writes handle, before starting and after joining the
	// client's workers. runGate serializes Runs; workers invoke it synchronously.
	handle func(context.Context, Event)
}

// New constructs a long-polling bot without making a network request. Token
// authentication happens on the first API call; credentials are never logged.
func New(token string) (*Bot, error) {
	return newBot(token)
}

// newBot permits a local API server in tests without exposing client options
// that could override the adapter's privacy and ordering guarantees.
func newBot(token string, options ...tgbot.Option) (*Bot, error) {
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("telegram: invalid token")
	}
	b := &Bot{runGate: make(chan struct{}, 1)}
	options = append(options,
		tgbot.WithSkipGetMe(),
		tgbot.WithWorkers(1),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithAllowedUpdates(tgbot.AllowedUpdates{"message", "callback_query"}),
		// The library's default error handler logs arbitrary API responses. Those
		// may contain credentials or user content, so do not pass them to logging.
		tgbot.WithErrorsHandler(func(error) {}),
		tgbot.WithDefaultHandler(b.receive),
	)
	// Keep requests bounded, including Send calls with no caller deadline.
	// Do not follow redirects to a different API endpoint.
	defaults := []tgbot.Option{tgbot.WithHTTPClient(time.Minute, &http.Client{
		Timeout:       time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})}
	api, err := tgbot.New(token, append(defaults, options...)...)
	if err != nil {
		return nil, errors.New("telegram: could not initialize bot")
	}
	b.api = api
	return b, nil
}

// Run blocks until ctx is canceled and any active handler returns. Handlers run
// one at a time in polling order and must respect ctx for prompt shutdown.
// Concurrent Runs on the same Bot wait for the active Run or their own context.
// A nil handle discards events (callbacks are still acknowledged).
func (b *Bot) Run(ctx context.Context, handle func(context.Context, Event)) {
	if ctx.Err() != nil {
		return
	}
	select {
	case b.runGate <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { b.handle = nil; <-b.runGate }()
	b.handle = handle
	b.api.Start(ctx)
}

func (b *Bot) receive(ctx context.Context, api *tgbot.Bot, update *models.Update) {
	if ctx.Err() != nil || update == nil {
		return
	}
	var event Event
	var ok bool
	if query := update.CallbackQuery; query != nil {
		acknowledgeCallback(ctx, api, query.ID)
		event, ok = callbackEvent(query)
	} else {
		event, ok = messageEvent(update.Message)
	}
	if ok && ctx.Err() == nil && b.handle != nil {
		event.ID = update.ID
		b.handle(ctx, event)
	}
}

func acknowledgeCallback(ctx context.Context, api *tgbot.Bot, id string) {
	if id == "" {
		return
	}
	// Acknowledge before invoking application code, even when rejecting an
	// unsupported callback. Bound the wait and never retry this write.
	ackCtx, cancel := context.WithTimeout(ctx, callbackTimeout)
	defer cancel()
	_, _ = api.AnswerCallbackQuery(ackCtx, &tgbot.AnswerCallbackQueryParams{CallbackQueryID: id})
}

func callbackEvent(query *models.CallbackQuery) (Event, bool) {
	if query.Data == "" || query.InlineMessageID != "" || query.From.IsBot ||
		!privateSender(callbackChat(query.Message), query.From.ID) {
		return Event{}, false
	}
	return Event{User: query.From.ID, Callback: query.Data}, true
}

func callbackChat(message models.MaybeInaccessibleMessage) *models.Chat {
	switch message.Type {
	case models.MaybeInaccessibleMessageTypeMessage:
		if message.Message != nil {
			return &message.Message.Chat
		}
	case models.MaybeInaccessibleMessageTypeInaccessibleMessage:
		if message.InaccessibleMessage != nil {
			return &message.InaccessibleMessage.Chat
		}
	}
	return nil
}

func messageEvent(message *models.Message) (Event, bool) {
	if message == nil || message.Text == "" || message.From == nil || message.From.IsBot ||
		message.SenderChat != nil || message.BusinessConnectionID != "" ||
		!privateSender(&message.Chat, message.From.ID) {
		return Event{}, false
	}
	return Event{User: message.From.ID, Text: message.Text}, true
}

func privateSender(chat *models.Chat, user int64) bool {
	return chat != nil && chat.Type == models.ChatTypePrivate && user > 0 && chat.ID == user
}

// Send sends text literally, with link previews disabled. Long text is split
// without breaking UTF-8 or exceeding 4096 UTF-16 units. Buttons appear in their
// own rows on the final chunk only. Validate everything before sending; stop on
// the first failed chunk, without retrying (earlier chunks may have arrived).
// Concurrent Send calls may interleave chunks, but never share mutable state.
func (b *Bot) Send(ctx context.Context, user int64, text string, buttons []Button) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if user <= 0 {
		return errors.New("telegram: recipient must be a private user")
	}
	if text == "" || !utf8.ValidString(text) {
		return errors.New("telegram: text must be nonempty valid UTF-8")
	}
	keyboard, err := buildKeyboard(buttons)
	if err != nil {
		return err
	}
	return b.sendChunks(ctx, user, text, keyboard)
}

func buildKeyboard(buttons []Button) (*models.InlineKeyboardMarkup, error) {
	if len(buttons) == 0 {
		return nil, nil
	}
	keyboard := &models.InlineKeyboardMarkup{InlineKeyboard: make([][]models.InlineKeyboardButton, 0, len(buttons))}
	for _, button := range buttons {
		if !validButton(button) {
			return nil, errors.New("telegram: button requires a label and either a URL or 1 to 64 bytes of callback data")
		}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{{Text: button.Label, CallbackData: button.Data, URL: button.URL}})
	}
	return keyboard, nil
}

func validButton(button Button) bool {
	return strings.TrimSpace(button.Label) != "" && utf8.ValidString(button.Label) &&
		utf8.ValidString(button.Data) && utf8.ValidString(button.URL) &&
		(button.Data == "") != (button.URL == "") && len(button.Data) <= 64
}

func (b *Bot) sendChunks(ctx context.Context, user int64, text string, keyboard *models.InlineKeyboardMarkup) error {
	for text != "" {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk, rest := splitText(text)
		params := &tgbot.SendMessageParams{
			ChatID:             user,
			Text:               chunk,
			LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: tgbot.True()},
		}
		if rest == "" && keyboard != nil {
			params.ReplyMarkup = keyboard
		}
		if _, err := b.api.SendMessage(ctx, params); err != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Do not expose transport URLs or arbitrary server error descriptions.
			return errors.New("telegram: send message failed")
		}
		text = rest
	}
	return nil
}

func splitText(text string) (string, string) {
	units := 0
	for i, r := range text {
		width := 1
		if r > 0xffff {
			width = 2
		}
		if units+width > messageLimit {
			return text[:i], text[i:]
		}
		units += width
	}
	return text, ""
}

// Username derives the return-link destination from the authenticated bot.
func (b *Bot) Username(ctx context.Context) (string, error) {
	info, err := b.api.GetMe(ctx)
	if err != nil || !info.IsBot || !regexp.MustCompile("^[A-Za-z0-9_]{5,32}$").MatchString(info.Username) {
		return "", errors.New("telegram: getMe failed")
	}
	return info.Username, nil
}
