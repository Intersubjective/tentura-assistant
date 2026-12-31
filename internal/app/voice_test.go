package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Intersubjective/tentura-assistant/internal/telegram"
)

type recordingBot struct {
	*fake
	messages []string
}

func (b *recordingBot) Send(ctx context.Context, u int64, text string, buttons []telegram.Button) error {
	b.messages = append(b.messages, text)
	return b.fake.Send(ctx, u, text, buttons)
}
func TestVoiceApprovalAndLimits(t *testing.T) {
	a, f := setup()
	bot := &recordingBot{fake: f}
	a.bot = bot
	voice := &telegram.Voice{FileID: "file-secret", Seconds: 20}
	send := func() { f.id++; a.Handle(t.Context(), telegram.Event{ID: f.id, User: 1, Voice: voice}) }
	send()
	if !strings.Contains(f.text, "unavailable") {
		t.Fatal(f.text)
	}
	var downloads int
	var failure error
	transcript := "draft"
	a.EnableVoice(func(_ context.Context, id string) ([]byte, error) { downloads++; return []byte(id), nil }, func(_ context.Context, data []byte, secs int) (string, error) {
		if string(data) != voice.FileID || secs != 20 {
			t.Error("wrong voice")
		}
		return transcript, failure
	})
	send()
	f.connect(t, a, 1)
	voice.Seconds = 301
	send()
	voice.Seconds = 20
	voice.Bytes = telegram.MaxMediaBytes + 1
	send()
	voice.Bytes = 100
	if downloads != 0 {
		t.Fatal("premature download")
	}
	send()
	if f.asks != 1 || len(f.calls) != 0 || bot.messages[len(bot.messages)-2] != "Transcript: draft" || strings.Contains(string(f.data[1]), voice.FileID) {
		t.Fatal(bot.messages)
	}
	button := f.button(t)
	a.Handle(t.Context(), telegram.Event{ID: f.id, User: 1, Voice: voice})
	if downloads != 1 {
		t.Fatal("duplicate")
	}
	f.send(a, 1, button)
	if len(f.calls) != 1 || f.calls[0] != "tentura_request_draft" {
		t.Fatal(f.calls)
	}
	transcript = "/disconnect"
	send()
	if f.revokes != 0 || f.asks != 2 {
		t.Fatal("voice executed control")
	}
	failure = errors.New("secret")
	send()
	if f.asks != 2 || !strings.Contains(f.text, "Could not transcribe") {
		t.Fatal(f.text)
	}
	for range 28 {
		send()
	}
	if downloads != 30 || !strings.Contains(f.text, "Hourly") {
		t.Fatal(downloads, f.text)
	}
}

func TestVoiceAfterAlbumRequiresButton(t *testing.T) {
	a, f := photosSetup(t, "")
	a.EnableVoice(func(context.Context, string) ([]byte, error) { return []byte("voice"), nil },
		func(context.Context, []byte, int) (string, error) { return "upload", nil })
	f.id++
	a.Handle(t.Context(), telegram.Event{ID: f.id, User: 1, Voice: &telegram.Voice{FileID: "voice", Seconds: 2}})
	if len(f.downloads) != 0 || f.staged != 0 || !strings.Contains(f.text, "My title") {
		t.Fatal(f.text)
	}
	f.send(a, 1, f.button(t))
	if f.staged != 1 {
		t.Fatal("one press must stage only one photo")
	}
	f.send(a, 1, f.button(t))
	if f.staged != 2 {
		t.Fatal("missing staged photos")
	}
}
