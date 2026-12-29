package telegram

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestMessageEventPrivacy(t *testing.T) {
	for _, tt := range []struct {
		name, message string
		want          Event
		ok            bool
	}{
		{"private", `{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"hello"}`, Event{User: 42, Text: "hello"}, true},
		{"nil", `null`, Event{}, false},
		{"sender chat", `{"chat":{"id":42,"type":"private"},"from":{"id":42},"sender_chat":{"id":42},"text":"hello"}`, Event{}, false},
		{"business", `{"chat":{"id":42,"type":"private"},"from":{"id":42},"business_connection_id":"business","text":"hello"}`, Event{}, false},
		{"zero sender", `{"chat":{"id":0,"type":"private"},"from":{"id":0},"text":"hello"}`, Event{}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var message *models.Message
			if err := json.Unmarshal([]byte(tt.message), &message); err != nil {
				t.Fatal(err)
			}
			got, ok := messageEvent(message)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("messageEvent = (%+v, %v); want (%+v, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestCallbackEventPrivacy(t *testing.T) {
	for _, tt := range []struct {
		name, query string
		ok          bool
	}{
		{"accessible", `{"from":{"id":42},"message":{"date":1,"chat":{"id":42,"type":"private"}},"data":"chosen"}`, true},
		{"inaccessible", `{"from":{"id":42},"message":{"date":0,"chat":{"id":42,"type":"private"}},"data":"chosen"}`, true},
		{"no message", `{"from":{"id":42},"data":"chosen"}`, false},
		{"empty data", `{"from":{"id":42},"message":{"date":1,"chat":{"id":42,"type":"private"}}}`, false},
		{"bot", `{"from":{"id":42,"is_bot":true},"message":{"date":1,"chat":{"id":42,"type":"private"}},"data":"chosen"}`, false},
		{"inline", `{"from":{"id":42},"inline_message_id":"inline","message":{"date":1,"chat":{"id":42,"type":"private"}},"data":"chosen"}`, false},
		{"mismatch", `{"from":{"id":43},"message":{"date":1,"chat":{"id":42,"type":"private"}},"data":"chosen"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var query models.CallbackQuery
			if err := json.Unmarshal([]byte(tt.query), &query); err != nil {
				t.Fatal(err)
			}
			got, ok := callbackEvent(&query)
			want := Event{}
			if tt.ok {
				want = Event{User: 42, Callback: "chosen"}
			}
			if got != want || ok != tt.ok {
				t.Fatalf("callbackEvent = (%+v, %v); want (%+v, %v)", got, ok, want, tt.ok)
			}
		})
	}
}

func TestBuildKeyboardValidation(t *testing.T) {
	invalid := string([]byte{255})
	for _, button := range []Button{
		{Label: " \t", Data: "x"}, {Label: invalid, Data: "x"},
		{Label: "label", Data: invalid}, {Label: "label", URL: invalid},
		{Label: "label"}, {Label: "label", Data: "x", URL: "https://example.com"},
		{Label: "label", Data: strings.Repeat("x", 65)},
	} {
		if keyboard, err := buildKeyboard([]Button{{Label: "valid", Data: "x"}, button}); err == nil || keyboard != nil {
			t.Fatalf("invalid button accepted: %#v", button)
		}
	}
	keyboard, err := buildKeyboard(nil)
	if err != nil || keyboard != nil {
		t.Fatalf("empty keyboard = %v, %v", keyboard, err)
	}
	buttons := []Button{{Label: "callback", Data: strings.Repeat("x", 64)}, {Label: "link", URL: "https://example.com"}}
	keyboard, err = buildKeyboard(buttons)
	if err != nil {
		t.Fatal(err)
	}
	want := &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{
		{{Text: "callback", CallbackData: strings.Repeat("x", 64)}}, {{Text: "link", URL: "https://example.com"}},
	}}
	if !reflect.DeepEqual(keyboard, want) {
		t.Fatalf("keyboard = %#v; want %#v", keyboard, want)
	}
}
