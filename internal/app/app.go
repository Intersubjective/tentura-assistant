// Package app owns the trusted chat identity, persisted state and effect boundary.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"github.com/Intersubjective/tentura-assistant/internal/link"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

type repository interface {
	Claim(context.Context, int64) (bool, error)
	WithLock(context.Context, int64, func() error) error
	Load(context.Context, int64) ([]byte, int64, error)
	Save(context.Context, int64, int64, []byte) error
}
type messenger interface {
	Send(context.Context, int64, string, []telegram.Button) error
}
type remote interface {
	Authorize(string, string) string
	Exchange(context.Context, string, string) (tentura.Token, error)
	Refresh(context.Context, string) (tentura.Token, error)
	Revoke(context.Context, string) error
	Call(context.Context, string, string, map[string]any) (json.RawMessage, error)
}
type assistant interface {
	Ask(context.Context, []agent.Message, []string, string, func(context.Context, string, map[string]any) (json.RawMessage, error)) (agent.Reply, error)
}
type App struct {
	downloadVoice            func(context.Context, string) ([]byte, error)
	transcribe               func(context.Context, []byte, int) (string, error)
	db                       repository
	bot                      messenger
	api                      remote
	model                    assistant
	public, issuer, username string
	links                    link.Pending
}

func New(db repository, bot messenger, api remote, model assistant, public, issuer, username string) *App {
	return &App{db: db, bot: bot, api: api, model: model, public: public, issuer: issuer, username: username}
}

type state struct {
	Token    tentura.Token
	Draft    agent.Reference
	Recent   []agent.Reference
	History  []agent.Message
	Memories []string
	// Task is the request behind the pending change; Steps counts continuations.
	Task  string
	Steps int
	// Speaks is "ru" while the user writes in Russian.
	Speaks    string
	Pending   *approval
	Photos    *album
	Window    time.Time
	Questions int
}
type turn struct {
	language
	*App
	names         names
	cards         cards
	list          catalog.List
	ctx           context.Context
	user, version int64
	state
}

func (a *App) Handle(parent context.Context, e telegram.Event) {
	if e.User <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	t := &turn{language: locale(e.Language), App: a, ctx: ctx, user: e.User}
	claimed, err := a.db.Claim(ctx, e.ID)
	if err == nil && !claimed {
		return
	}
	// Optional: fakes and the tester harness need no typing status.
	if t, ok := a.bot.(interface {
		Typing(context.Context, int64) func()
	}); ok && err == nil {
		defer t.Typing(ctx, e.User)()
	}
	if err == nil {
		err = a.db.WithLock(ctx, e.User, func() error {
			return t.process(e)
		})
	}
	if err != nil {
		// Upstream errors can include credentials, URL query strings or chat content.
		slog.Warn("chat turn failed")
		if os.Getenv("LOG_ERROR_DETAILS") == "true" {
			slog.Warn("chat turn cause", "error", err.Error())
		}
		msg := t.failure(err)
		if errors.Is(parent.Err(), context.Canceled) {
			// The lock or even Claim can be interrupted before respond sees the text.
			if !strings.HasPrefix(e.Text, "/") {
				t.hearLanguage(e.Text)
			}
			msg = t.tr("I'm restarting. Please repeat your message shortly. Check Tentura before repeating an action.", "Бот перезапускается. Повторите сообщение чуть позже. Перед повтором действия проверьте результат в Tentura.")
		}
		if trace := agent.TraceOf(ctx); trace != nil {
			trace.Errors = append(trace.Errors, err.Error())
		}
		notify, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer stop()
		_ = a.bot.Send(notify, e.User, msg, nil)
	}
}

func (t *turn) save() error {
	b, err := json.Marshal(t.state)
	if err != nil {
		return err
	}
	if err = t.db.Save(t.ctx, t.user, t.version, b); err != nil {
		return err
	}
	t.version++
	return nil
}

func (t *turn) say(msg string, buttons ...telegram.Button) error {
	return t.bot.Send(t.ctx, t.user, msg, buttons)
}

const help = `Ask me to find people, search Requests, check Activity or draft a Request. I can also chat normally.
Changes require a confirmation button. For deletion and other irreversible actions use the Tentura app.
/memory — list saved facts
/forget N — remove a fact and clear chat context
/forget all — remove all facts and clear chat context
/clear — clear recent chat and pending approval
/disconnect — unlink Tentura and erase local chat and memories
/connect — link Tentura`

func (t *turn) handle(e telegram.Event) error {
	text := strings.TrimSpace(e.Text)
	if e.Voice != nil {
		return t.voice(e.Voice)
	}
	if e.Photos != nil {
		return t.receivePhotos(e.Photos.FileIDs, text)
	}
	return t.handleText(e, text)
}

func (t *turn) handleText(e telegram.Event, text string) error {
	switch {
	case e.Callback != "":
		return t.decide(e.Callback)
	case text == "/help":
		return t.showHelp()
	case text == "/disconnect":
		return t.disconnect()
	case strings.HasPrefix(text, "/start "):
		return t.finish(strings.TrimSpace(text[7:]))
	case text == "/start" || text == "/connect" || t.Token.Access == "":
		return t.start()
	default:
		return t.command(text)
	}
}

func (t *turn) command(text string) error {
	switch {
	case text == "/memory":
		return t.listMemories()
	case text == "/clear":
		return t.clear()
	case strings.HasPrefix(text, "/forget "):
		return t.forget(strings.TrimSpace(text[8:]))
	case text == "" || strings.HasPrefix(text, "/"):
		return t.showHelp()
	default:
		return t.ask(text)
	}
}

func (t *turn) clear() error {
	t.Draft = agent.Reference{}
	t.Recent = nil
	t.History = nil
	t.Task = ""
	t.Photos = nil
	t.Pending = nil
	if err := t.save(); err != nil {
		return err
	}
	return t.say(fmt.Sprintf(t.tr("Chat context cleared. Saved facts remaining: %d.", "Контекст очищен. Сохранено фактов: %d."), len(t.Memories)))
}

func (t *turn) forget(s string) error {
	if s == "all" {
		t.Memories = nil
		return t.clear()
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > len(t.Memories) {
		return t.say(t.tr("Choose a number from /memory or use /forget all.", "Выберите номер из /memory или используйте /forget all."))
	}
	t.Memories = append(t.Memories[:n-1], t.Memories[n:]...)
	return t.clear()
}

func (a *App) EnableVoice(download func(context.Context, string) ([]byte, error), transcribe func(context.Context, []byte, int) (string, error)) {
	a.downloadVoice, a.transcribe = download, transcribe
}

func (t *turn) showHelp() error {
	if t.transcribe != nil {
		return t.say(t.tr(help, helpRU) + t.tr("\nVoice notes up to 5 minutes are sent to Cloudflare for transcription.", "\nДля расшифровки голосовые сообщения до 5 минут отправляются в Cloudflare."))
	}
	return t.say(t.tr(help, helpRU))
}

func (t *turn) voice(v *telegram.Voice) error {
	if t.transcribe == nil {
		return t.say(t.tr("Voice is unavailable. Please send text.", "Голосовые сообщения недоступны. Пришлите текст."))
	}
	if t.Token.Access == "" {
		return t.start()
	}
	if v.Seconds < 0 || v.Seconds > 300 || v.Bytes < 0 || v.Bytes > telegram.MaxMediaBytes {
		return t.say(t.tr("Send a voice note up to 5 minutes and 5 MiB.", "Пришлите голосовое сообщение до 5 минут и 5 МиБ."))
	}
	return t.question("", v)
}

func (t *turn) ask(text string) error { return t.question(text, nil) }

func (t *turn) question(text string, v *telegram.Voice) error {
	if time.Since(t.Window) >= time.Hour {
		t.Window = time.Now()
		t.Questions = 0
	}
	if t.Questions >= 30 {
		return t.say(t.tr("Hourly limit reached. Try again later.", "Достигнут лимит запросов в час. Попробуйте позже."))
	}
	t.Questions++
	t.Pending = nil
	if err := t.save(); err != nil {
		return err
	}
	if v != nil {
		if err := t.ensureAccess(t.ctx); err != nil {
			return err
		}
		audio, err := t.downloadVoice(t.ctx, v.FileID)
		if err != nil {
			return t.say(t.tr("Could not read the voice note. Please send Ogg Opus or text.", "Не удалось прочитать запись. Пришлите Ogg Opus или текст."))
		}
		text, err = t.transcribe(t.ctx, audio, v.Seconds)
		if err != nil {
			return t.say(t.tr("Could not transcribe the voice note. Please retry or send text.", "Не удалось расшифровать запись. Попробуйте ещё раз или пришлите текст."))
		}
		if len(text) > agent.MaxInputBytes {
			return t.say(t.tr("Transcript too long. Please split your voice note.", "Слишком длинная запись. Разделите её на части."))
		}
		if err = t.say(t.tr("Transcript: ", "Расшифровка: ") + text); err != nil {
			return err
		}
	}
	return t.respond(text)
}

func (t *turn) respond(text string) error {
	t.hearLanguage(text)
	if err := t.ensureAccess(t.ctx); err != nil {
		return err
	}
	if err := t.loadCatalog(t.ctx); err != nil {
		return err
	}
	ctx := agent.WithRussian(t.ctx, bool(t.language))
	if t.list != nil {
		ctx = agent.WithCatalog(ctx, t.list)
	}
	if t.Photos != nil && time.Now().Before(t.Photos.Expires) {
		ctx = agent.WithPhotos(ctx, len(t.Photos.IDs))
	} else {
		t.Photos = nil
	}
	reply, err := t.askModel(ctx, text)
	if err != nil {
		return err
	}
	if reply.Proposal != nil {
		t.startTask(text, *reply.Proposal)
		return t.offer(*reply.Proposal)
	}
	t.Task = ""
	t.History = append(t.History, agent.Message{Role: "user", Content: text}, agent.Message{Role: "assistant", Content: reply.Text})
	if n := len(t.History); n > 16 {
		t.History = t.History[n-16:]
	}
	if err := t.save(); err != nil {
		return err
	}
	if err := t.say(reply.Text); err != nil {
		return err
	}
	t.sendCards(reply.Text)
	return nil
}

func (t *turn) modelRead(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
	b, err := t.read(ctx, name, args)
	if err == nil {
		if t.list != nil {
			if _, err = readResult(b); err != nil {
				return nil, err
			}
		}
		var data any
		if json.Unmarshal(b, &data) == nil {
			if t.names == nil {
				t.names = names{}
			}
			t.names.index(data)
			t.indexResults(name, data)
		}
		t.cards.collect(name, b)
	}
	return b, err
}

func (t *turn) refresh(ctx context.Context) error {
	tok, err := t.api.Refresh(ctx, t.Token.Refresh)
	if err != nil {
		return err
	}
	t.Token = tok
	return t.save()
}

func (t *turn) call(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
	if t.list != nil && !t.list[name].Valid(args) {
		return nil, catalog.ErrInvalid
	}
	if err := t.ensureAccess(ctx); err != nil {
		return nil, err
	}
	if trace := agent.TraceOf(ctx); trace != nil {
		trace.Calls = append(trace.Calls, agent.Call{Name: name, Args: args})
	}
	finish := agent.Measure(ctx, "mcp", name)
	raw, err := t.api.Call(ctx, t.Token.Access, name, args)
	finish()
	if trace := agent.TraceOf(ctx); trace != nil {
		var result struct{ Code string }
		if json.Unmarshal(raw, &result) == nil && result.Code != "" {
			trace.Errors = append(trace.Errors, name+": "+result.Code)
		}
	}
	return raw, err
}

func (t *turn) read(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {

	if t.list != nil {
		if tool := t.list[name]; !tool.Read() || !tool.Valid(args) {
			return nil, catalog.ErrInvalid
		}
	} else {
		switch name {
		case "tentura_field_search", "tentura_people_context", "tentura_person_get", "tentura_request_search", "tentura_inbox", "tentura_request_get":
		default:
			return nil, errors.New("operation outside read grant")
		}
	}
	b, err := t.call(ctx, name, args)
	if err != nil && !errors.Is(err, tentura.ErrUnauthorized) {
		return nil, errors.Join(errLookup, err)
	}
	if !errors.Is(err, tentura.ErrUnauthorized) {
		return b, err
	}
	if err = t.refresh(ctx); err != nil {
		return nil, err
	}
	return t.call(ctx, name, args)
}

func (t *turn) process(e telegram.Event) error {
	b, v, err := t.db.Load(t.ctx, e.User)
	if err != nil {
		return err
	}
	t.version = v
	if len(b) > 0 {
		if err = json.Unmarshal(b, &t.state); err != nil {
			return err
		}
	}
	if t.Speaks == "ru" {
		t.language = locale("ru")
	}
	return t.handle(e)
}

func (t *turn) listMemories() error {
	if len(t.Memories) == 0 {
		return t.say(t.tr("No saved memories.", "Нет сохранённых фактов."))
	}
	var out strings.Builder
	for i, m := range t.Memories {
		fmt.Fprintf(&out, "%d. %s\n", i+1, m)
	}
	return t.say(out.String())
}

func (t *turn) ensureAccess(ctx context.Context) error {
	if time.Until(t.Token.Expires) < time.Minute {
		return t.refresh(ctx)
	}
	return nil
}
