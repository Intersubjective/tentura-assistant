package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
)

type photoFake struct {
	*fake
	downloads []string
	staged    int
	attempts  int
	bad       bool
	cover     int
	media     string
}

func (f *photoFake) DownloadPhoto(_ context.Context, id string) ([]byte, error) {
	f.downloads = append(f.downloads, id)
	return []byte(id), nil
}

func (f *photoFake) Ask(_ context.Context, _ []agent.Message, _ []string, input string, _ func(context.Context, string, map[string]any) (json.RawMessage, error)) (agent.Reply, error) {
	if strings.HasPrefix(input, "[Application note") {
		return agent.Reply{Text: followUpDone}, nil
	}
	if input != "upload" {
		return agent.Reply{Text: "which Request?"}, nil
	}
	return agent.Reply{Proposal: &agent.Proposal{Kind: "append_photos", RequestID: "B123", Cover: f.cover}}, nil
}

func (f *photoFake) Call(ctx context.Context, a, tool string, args map[string]any) (json.RawMessage, error) {
	switch tool {
	case "tentura_request_state":
		if f.media != "" {
			return json.RawMessage(f.media), nil
		}
		return json.RawMessage(`{"id":"B123","relation":{"accessReasons":["author"]},"media":{"canAppendPhotos":true,"items":[{"id":"old"}],"nextCursor":null}}`), nil
	case "tentura_request_media_stage":
		f.staged++
		if f.bad || args["request_id"] != "B123" || args["operation_id"] == nil || args["file"].(map[string]any)["base64"] != []string{"cGljQQ==", "cGljQg=="}[f.staged-1] {
			return json.RawMessage(`{"code":"refused"}`), nil
		}
		return json.RawMessage(fmt.Sprintf(`{"request_id":"B123","image_id":"new%d"}`, f.staged)), nil
	case "tentura_request_media_append":
		f.attempts++
		if fmt.Sprint(args["image_ids"]) != "[new1 new2]" || args["cover_image_id"] != "new1" || args["request_id"] != "B123" {
			return nil, fmt.Errorf("wrong append")
		}
		if f.attempts == 1 && args["confirm"] == nil {
			return json.RawMessage(`{"code":"confirmation_required","operation_id":"confirm-id","summary":"Confirm photos."}`), nil
		}
		if args["confirm"] == true && args["operation_id"] == "confirm-id" {
			return json.RawMessage(`{"request_id":"B123"}`), nil
		}
	}
	return f.fake.Call(ctx, a, tool, args)
}

func photosSetup(t *testing.T, caption string) (*App, *photoFake) {
	a, base := setup()
	f := &photoFake{fake: base, cover: 1}
	a.api = f
	a.bot = f
	a.model = f
	f.connect(t, a, 1)
	f.id++
	a.Handle(t.Context(), telegram.Event{ID: f.id, User: 1, Text: caption, Photos: &telegram.Album{FileIDs: []string{"picA", "picB"}}})
	return a, f
}

func TestAlbumApproval(t *testing.T) {
	a, f := photosSetup(t, "upload")
	if !strings.Contains(f.text, "My title") || !strings.Contains(f.text, "#1") || len(f.downloads) != 0 {
		t.Fatal(f.text)
	}
	button := f.button(t)
	f.send(a, 2, button)
	if len(f.downloads) > 0 {
		t.Fatal("other user")
	}
	f.send(a, 1, button)
	if f.staged != 1 || f.attempts != 0 {
		t.Fatal("expected only the first upload")
	}
	f.send(a, 1, f.button(t))
	if f.staged != 2 || f.attempts != 0 {
		t.Fatal("expected only the second upload")
	}
	f.send(a, 1, f.button(t))
	if fmt.Sprint(f.downloads) != "[picA picB]" || f.attempts != 1 || !strings.Contains(f.text, "Confirm photos.") {
		t.Fatal(f.text, f.downloads)
	}
	confirm := f.button(t)
	f.send(a, 1, button)
	f.send(a, 1, confirm)
	if f.staged != 2 || f.attempts != 2 || !strings.Contains(f.text, "Added") {
		t.Fatal(f.text)
	}
	f.send(a, 1, confirm)
	if f.attempts != 2 {
		t.Fatal("replayed")
	}
}

func TestPhotoFollowup(t *testing.T) {
	for _, mode := range []string{"cancel", "changed", "failed", "clear", "expired", "invalid", "disconnect caption"} {
		t.Run(mode, func(t *testing.T) {
			caption := ""
			if mode == "disconnect caption" {
				caption = "/disconnect"
			}
			a, f := photosSetup(t, caption)
			if f.revokes != 0 {
				t.Fatal("caption executed")
			}
			switch mode {
			case "clear":
				f.send(a, 1, "/clear")
			case "expired":
				var s state
				if err := json.Unmarshal(f.data[1], &s); err != nil {
					t.Fatal(err)
				}
				s.Photos.Expires = time.Now().Add(-time.Hour)
				f.data[1], _ = json.Marshal(s)
			case "invalid":
				f.cover = 3
			}
			f.send(a, 1, "upload")
			if mode == "clear" || mode == "expired" || mode == "invalid" {
				if len(f.buttons) > 0 {
					t.Fatal("unexpected approval")
				}
				return
			}
			button := f.button(t)
			switch mode {
			case "cancel":
				button = strings.Replace(button, "yes:", "no:", 1)
			case "changed":
				f.change = true
			case "failed":
				f.bad = true
			default:
				return
			}
			f.send(a, 1, button)
			if f.attempts != 0 || mode != "failed" && len(f.downloads) > 0 {
				t.Fatal(f.text)
			}
		})
	}
}

func TestPhotoTargetFailsClosedBeforeDownload(t *testing.T) {
	for name, media := range map[string]string{
		"old server":    `{"id":"B123","relation":{"accessReasons":["author"]},"media":{"items":[]}}`,
		"non-author":    `{"id":"B123","relation":{"accessReasons":["reader"]},"media":{"items":[],"canAppendPhotos":true}}`,
		"full":          `{"id":"B123","relation":{"accessReasons":["author"]},"media":{"items":[1,2,3,4,5,6,7,8,9],"canAppendPhotos":true}}`,
		"wrong request": `{"id":"B124","relation":{"accessReasons":["author"]},"media":{"items":[],"canAppendPhotos":true}}`,
		"incomplete":    `{"id":"B123","relation":{"accessReasons":["author"]},"media":{"items":[],"nextCursor":"more","canAppendPhotos":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			a, f := photosSetup(t, "upload")
			f.media = media
			f.send(a, 1, f.button(t))
			if len(f.downloads) > 0 || f.text != photoUnavailable {
				t.Fatal(f.text)
			}
		})
	}
}
