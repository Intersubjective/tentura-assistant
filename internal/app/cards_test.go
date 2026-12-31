package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

func TestCardsCollectOnlyVisibleSearchResultsAndFirstFive(t *testing.T) {
	var c cards
	c.collect("tentura_request_get", json.RawMessage(`{"items":[{"id":"ignored","title":{"text":"ignored"}}]}`))
	c.collect("tentura_field_search", json.RawMessage(`{"requests":[{"id":"hidden","title":{"text":"private"},"hidden":true},{"id":"a","title":{"text":"First <b>title</b>"}},{"id":"a","title":{"text":"duplicate"}},{"id":"","title":{"text":"missing ID"}},{"id":"blank","title":{"text":" "}}]}`))
	c.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"later duplicate"}},{"id":"b","title":{"text":"Second"}},{"id":"c","title":{"text":"Third"}},{"id":"d","title":{"text":"Fourth"}},{"id":"e","title":{"text":"Fifth"}},{"id":"f","title":{"text":"Sixth"}}]}`))
	tr, api, bot := cardTestTurn(t)
	tr.cards = c
	tr.sendCards("First <b>title</b> Second Third Fourth Fifth")
	if !reflect.DeepEqual(api.ids, []string{"a", "b", "c", "d", "e"}) {
		t.Fatalf("cover requests = %v", api.ids)
	}
	if len(bot.photos) != 5 || bot.photos[0].caption != "First <b>title</b>" {
		t.Fatalf("photos = %#v", bot.photos)
	}
	for _, p := range bot.photos {
		if p.user != 71 || !bytes.Equal(p.data, api.image) {
			t.Fatal("wrong photo destination or data")
		}
	}
}

func TestCardsIgnoreMalformedAndUnsuccessfulResults(t *testing.T) {
	for _, raw := range []string{
		`not JSON`, `null`, `{"items":[{"id":"a","title":"wrong shape"}]}`,
		`{"items":[{"id":"a","title":{"text":"title"}}],"code":"refused"}`,
		`{"requests":[{"id":"a","title":{"text":"wrong envelope"}}]}`,
	} {
		t.Run(raw, func(t *testing.T) {
			tr, api, _ := cardTestTurn(t)
			tr.cards.collect("tentura_request_search", json.RawMessage(raw))
			tr.sendCards("A B C")
			if len(api.ids) != 0 {
				t.Fatalf("unexpected calls: %v", api.ids)
			}
		})
	}
}

func TestCardsValidateCoversAndContinueAfterFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response func([]byte) json.RawMessage
		err      error
		want     int
	}{
		{name: "valid PNG", want: 1},
		{name: "wrong ID", response: func(b []byte) json.RawMessage { return cardCover("other", b) }},
		{name: "missing ID", response: func(b []byte) json.RawMessage { return cardCover("", b) }},
		{name: "empty", response: func([]byte) json.RawMessage { return cardCover("a", nil) }},
		{name: "malformed JSON", response: func([]byte) json.RawMessage { return json.RawMessage(`{`) }},
		{name: "bad base64", response: func([]byte) json.RawMessage { return json.RawMessage(`{"request_id":"a","base64":"!"}`) }},
		{name: "URL", response: func([]byte) json.RawMessage { return cardCover("a", []byte("https://example.invalid/image.png")) }},
		{name: "fake PNG", response: func([]byte) json.RawMessage { return cardCover("a", []byte("\x89PNG\r\n\x1a\nnot an image")) }},
		{name: "fake WebP", response: func([]byte) json.RawMessage { return cardCover("a", []byte("RIFFxxxxWEBPVP8 garbage")) }},
		{name: "too large", response: func([]byte) json.RawMessage { return cardCover("a", make([]byte, (10<<20)+1)) }},
		{name: "call error", err: errors.New("offline")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, api, bot := cardTestTurn(t)
			api.err = tc.err
			if tc.response != nil {
				api.response = tc.response(api.image)
			}
			tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}}]}`))
			tr.sendCards("A B C")
			if len(bot.photos) != tc.want {
				t.Fatalf("sent %d photos, want %d", len(bot.photos), tc.want)
			}
			if len(api.ids) != 1 {
				t.Fatalf("expected one attempt, got %v", api.ids)
			}
		})
	}
	tr, api, bot := cardTestTurn(t)
	api.failFirst = true
	bot.err = errors.New("send failed")
	tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}},{"id":"b","title":{"text":"B"}},{"id":"c","title":{"text":"C"}}]}`))
	tr.sendCards("A B C")
	if !reflect.DeepEqual(api.ids, []string{"a", "b", "c"}) || len(bot.photos) != 2 {
		t.Fatal("failures stopped remaining cards", api.ids, len(bot.photos))
	}
}

func TestCardsStopWhenFetchOrSendExhaustsTotalBudget(t *testing.T) {
	for _, stage := range []string{"fetch", "send"} {
		t.Run(stage, func(t *testing.T) {
			tr, api, bot := cardTestTurn(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			tr.ctx = ctx
			api.wait = stage == "fetch"
			bot.wait = stage == "send"
			tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}},{"id":"b","title":{"text":"B"}}]}`))
			start := time.Now()
			tr.sendCards("A B C")
			if len(api.ids) != 1 || time.Since(start) > time.Second {
				t.Fatal("continued after shared budget expired", api.ids)
			}
		})
	}
}

func TestCardsRejectOtherImageFormatsAndTruncation(t *testing.T) {
	tr, api, bot := cardTestTurn(t)
	var b bytes.Buffer
	if err := gif.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	pngData := bytes.Clone(api.image)
	for _, data := range [][]byte{b.Bytes(), pngData[:len(pngData)/2]} {
		tr.cards = cards{}
		tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}}]}`))
		api.response = cardCover("a", data)
		tr.sendCards("A B C")
	}
	if len(bot.photos) != 0 {
		t.Fatal("sent unsupported or truncated image")
	}
}

func TestCardsAcceptJPEGAndWebP(t *testing.T) {
	tr, api, bot := cardTestTurn(t)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{b.Bytes(), webp} {
		tr.cards = cards{}
		tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}}]}`))
		api.response = cardCover("a", data)
		tr.sendCards("A B C")
	}
	if len(bot.photos) != 2 {
		t.Fatalf("sent %d photos", len(bot.photos))
	}
}

func TestCardsUseOneBoundedContextAndSkipUnsupportedMessenger(t *testing.T) {
	tr, api, bot := cardTestTurn(t)
	tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}},{"id":"b","title":{"text":"B"}}]}`))
	tr.sendCards("A B C")
	if len(api.contexts) != 2 || len(bot.contexts) != 2 {
		t.Fatal("missing calls")
	}
	ctx := api.contexts[0]
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 10*time.Second {
		t.Fatal("missing short total deadline")
	}
	for _, other := range append(api.contexts, bot.contexts...) {
		if ctx != other {
			t.Fatal("separate per-call deadlines")
		}
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("context not released")
	}
	tr.bot = &fake{}
	api.ids = nil
	tr.sendCards("A B C")
	if len(api.ids) != 0 {
		t.Fatal("fetched images without photo support")
	}
}

func TestCardsRespectCancellation(t *testing.T) {
	tr, api, bot := cardTestTurn(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tr.ctx = ctx
	tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}}]}`))
	tr.sendCards("A B C")
	if len(api.ids) != 0 || len(bot.photos) != 0 {
		t.Fatal("work after cancellation")
	}
}

type cardPhoto struct {
	user    int64
	data    []byte
	caption string
}
type cardBot struct {
	*fake
	photos   []cardPhoto
	contexts []context.Context
	err      error
	wait     bool
}

func (b *cardBot) SendPhoto(ctx context.Context, user int64, data []byte, caption string) error {
	b.contexts = append(b.contexts, ctx)
	b.photos = append(b.photos, cardPhoto{user, bytes.Clone(data), caption})
	if b.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	return b.err
}

type cardAPI struct {
	*fake
	ids       []string
	contexts  []context.Context
	image     []byte
	response  json.RawMessage
	err       error
	failFirst bool
	wait      bool
}

func (a *cardAPI) Call(ctx context.Context, access, name string, args map[string]any) (json.RawMessage, error) {
	if name != "tentura_request_cover" || access != "access" || len(args) != 1 {
		return nil, errors.New("unexpected cover call")
	}
	id, _ := args["request_id"].(string)
	a.ids = append(a.ids, id)
	a.contexts = append(a.contexts, ctx)
	if a.wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if a.err != nil {
		return nil, a.err
	}
	if a.failFirst && len(a.ids) == 1 {
		return nil, errors.New("first cover failed")
	}
	if a.response != nil {
		return a.response, nil
	}
	return cardCover(id, a.image), nil
}

func cardCover(id string, data []byte) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"request_id": id, "base64": base64.StdEncoding.EncodeToString(data)})
	return b
}

func cardTestTurn(t *testing.T) (*turn, *cardAPI, *cardBot) {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	f := &fake{}
	api := &cardAPI{fake: f, image: b.Bytes()}
	bot := &cardBot{fake: f}
	return &turn{App: &App{api: api, bot: bot}, ctx: t.Context(), user: 71, state: state{Token: tentura.Token{Access: "access", Expires: time.Now().Add(time.Hour)}}}, api, bot
}

// Keep titles as text; do not generate image links or inline image payloads.
func TestCardsDoNotExposeImagesInState(t *testing.T) {
	tr, _, _ := cardTestTurn(t)
	tr.cards.collect("tentura_request_search", json.RawMessage(`{"items":[{"id":"a","title":{"text":"A"}}]}`))
	tr.sendCards("A B C")
	b, err := json.Marshal(tr.state)
	if err != nil || strings.Contains(string(b), "base64") || len(tr.History) != 0 {
		t.Fatal("images entered persisted/model state")
	}
}

func TestWebPCoverBecomesTelegramPhoto(t *testing.T) {
	tr, api, bot := cardTestTurn(t)
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	api.response = cardCover("a", webp)
	tr.cards = cards{{"a", "Bike"}}
	tr.sendCards("Bike")
	if len(bot.photos) != 1 {
		t.Fatal("missing cover")
	}
	if _, err := jpeg.Decode(bytes.NewReader(bot.photos[0].data)); err != nil {
		t.Fatal(err)
	}
}

type searchSession struct{ *cardAPI }

func (s searchSession) Call(ctx context.Context, token, name string, args map[string]any) (json.RawMessage, error) {
	if name == "tentura_field_search" {
		return json.RawMessage(`{"requests":[{"id":"a","title":{"text":"Garden"}}],"people":[{"id":"u"}]}`), nil
	}
	return s.cardAPI.Call(ctx, token, name, args)
}

func TestSearchTurnOmitsCoverForUnrelatedAnswer(t *testing.T) {
	tr, api, bot := cardTestTurn(t)
	f := api.fake
	tr.model = f
	tr.api = searchSession{api}
	tr.db = f
	f.data = make(map[int64][]byte)
	if err := tr.ask("search"); err != nil {
		t.Fatal(err)
	}
	if f.text != "done" || len(bot.photos) != 0 {
		t.Fatal("missing reply or unrelated cover")
	}
	for _, tool := range []string{"tentura_request_cover", "tentura_request_media_stage", "tentura_request_media_append", "tentura_request_media_set"} {
		if _, err := tr.modelRead(tr.ctx, tool, nil); err == nil {
			t.Errorf("model allowed to call %s", tool)
		}
	}
}

func TestOnlyCardsMentionedInAnswer(t *testing.T) {
	tr, api, _ := cardTestTurn(t)
	tr.cards = cards{{"a", "Чай"}, {"b", "Челлендж: стартап за 15 минут"}}
	tr.sendCards("Пост не найден, уточните название. Чайник?")
	tr.sendCards("Запрос «чай» открыт.")
	if !reflect.DeepEqual(api.ids, []string{"a"}) {
		t.Fatal(api.ids)
	}
	if got := tr.plainReply("**Чай** для __людей__ B123456abcdef"); got != "Чай для людей" {
		t.Fatal(got)
	}
	if got := tr.plainReply("Пришлите ID поста"); strings.Contains(got, "ID") {
		t.Fatal(got)
	}
}
