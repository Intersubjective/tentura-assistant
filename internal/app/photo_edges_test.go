package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

type photoEdgeCall struct {
	tool string
	args map[string]any
}

type photoEdgeAPI struct {
	*photoFake
	replies map[string]string
	calls   []photoEdgeCall
}

func (f *photoEdgeAPI) Call(ctx context.Context, access, tool string, args map[string]any) (json.RawMessage, error) {
	f.calls = append(f.calls, photoEdgeCall{tool, args})
	if raw, ok := f.replies[tool]; ok {
		return json.RawMessage(raw), nil
	}
	return f.photoFake.Call(ctx, access, tool, args)
}

func photoEdgeTurn(t *testing.T) (*turn, *photoEdgeAPI) {
	t.Helper()
	a, base := setup()
	f := &photoEdgeAPI{photoFake: &photoFake{fake: base}, replies: map[string]string{}}
	a.api, a.bot = f, f.photoFake
	return &turn{App: a, ctx: t.Context(), user: 1, state: state{
		Token: tentura.Token{Access: "A", Expires: time.Now().Add(time.Hour)},
	}}, f
}

func TestPhotoAlbumSelectionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
		want bool
	}{
		{"empty", nil, false},
		{"one", []string{"picA"}, true},
		{"ten", []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}, true},
		{"eleven", []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"}, false},
		{"empty reference", []string{"picA", ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, f := photoEdgeTurn(t)
			tr.Pending = &approval{Nonce: "old"}
			tr.Photos = &album{IDs: []string{"old"}}
			before := time.Now()
			if err := tr.receivePhotos(tc.ids, ""); err != nil {
				t.Fatal(err)
			}
			var saved state
			if err := json.Unmarshal(f.data[1], &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Pending != nil || (saved.Photos != nil) != tc.want {
				t.Fatalf("saved pending = %#v, album = %#v", saved.Pending, saved.Photos)
			}
			if tc.want {
				if !slices.Equal(saved.Photos.IDs, tc.ids) || saved.Photos.Expires.Before(before.Add(10*time.Minute)) || !strings.Contains(f.text, fmt.Sprintf("Received %d photo(s)", len(tc.ids))) {
					t.Fatalf("album = %#v, reply = %q", saved.Photos, f.text)
				}
			} else if f.text != "Send 1–10 Telegram photos." {
				t.Fatalf("invalid album reply = %q", f.text)
			}
		})
	}
}

func TestPhotoOfferCoverBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cover int
		want  bool
	}{
		{"missing album", 0, false}, {"expired album", 0, false},
		{"negative cover", -1, false}, {"default cover", 0, true},
		{"first cover", 1, true}, {"last cover", 2, true}, {"outside album", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, f := photoEdgeTurn(t)
			tr.Photos = &album{IDs: []string{"picA", "picB"}, Expires: time.Now().Add(time.Hour)}
			if tc.name == "missing album" {
				tr.Photos = nil
			} else if tc.name == "expired album" {
				tr.Photos.Expires = time.Now().Add(-time.Hour)
			}
			if err := tr.offerPhotos(agent.Proposal{Kind: "append_photos", RequestID: "B123", Cover: tc.cover}); err != nil {
				t.Fatal(err)
			}
			if (tr.Pending != nil) != tc.want || len(f.downloads) != 0 {
				t.Fatalf("pending = %#v, downloads = %v", tr.Pending, f.downloads)
			}
			if !tc.want && (len(f.calls) != 0 || f.text != "Send your photos again and choose a cover by number.") {
				t.Fatalf("invalid selection read the target or had wrong reply: %v, %q", f.calls, f.text)
			}
		})
	}
}

func TestPhotoTargetRejectsUnverifiedMetadata(t *testing.T) {
	for name, raw := range map[string]string{
		"malformed":     `{`,
		"wrong request": `{"id":"other","title":{"text":"My title","by":"self"}}`,
		"not self":      `{"id":"B123","title":{"text":"My title","by":"other"}}`,
		"truncated":     `{"id":"B123","title":{"text":"My title","by":"self","truncated":true}}`,
		"empty title":   `{"id":"B123","title":{"text":"","by":"self"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			tr, f := photoEdgeTurn(t)
			f.replies["tentura_request_get"] = raw
			title, err := tr.photoTarget("B123", 1)
			if err != nil || title != "" || len(f.calls) != 1 {
				t.Fatalf("title = %q, error = %v, calls = %v", title, err, f.calls)
			}
		})
	}
}

func TestPhotoCapacityIncludesStagedAndAllowsExactlyTen(t *testing.T) {
	tr, f := photoEdgeTurn(t)
	if title, err := tr.photoTarget("B123", 9); err != nil || title != "My title" {
		t.Fatalf("exactly ten photos rejected: title = %q, error = %v", title, err)
	}
	f.media = `{"id":"B123","relation":{"accessReasons":["author"]},"media":{"items":[1,2,3,4,5,6,7,8,9],"canAppendPhotos":true}}`
	p := &approval{RequestID: "B123", Proposal: agent.Proposal{Title: "My title"}, Files: []string{"picA", "picB"}, Staged: []string{"staged"}}
	if err := tr.appendPhotos(p); err != nil {
		t.Fatal(err)
	}
	if len(f.downloads) != 0 || f.text != photoUnavailable {
		t.Fatalf("staged photos not counted: downloads = %v, reply = %q", f.downloads, f.text)
	}
}

func TestPhotoPreviewDescribesCoverAndCurrentUploadCount(t *testing.T) {
	for _, tc := range []struct {
		cover     int
		confirm   string
		count     int
		label     string
		coverText string
	}{
		{0, "", 3, "Upload photo", "Keep the current cover, or use #1 if there is none."},
		{2, "", 3, "Upload photo", "New cover: photo #2."},
		{0, "confirmation", 1, "Confirm attachment", "Keep the current cover, or use #1 if there is none."},
	} {
		t.Run(fmt.Sprintf("cover%d-confirm%t", tc.cover, tc.confirm != ""), func(t *testing.T) {
			p := &approval{RequestID: "B123", Proposal: agent.Proposal{Title: "My title", Cover: tc.cover}, Files: []string{"picA", "picB"}, Staged: []string{"new1"}, Confirmation: tc.confirm, Warning: "Review this warning."}
			title, label, body := p.photoPrompt(false)
			if label != tc.label || !strings.Contains(body, tc.coverText) || !strings.Contains(body, fmt.Sprintf("Add %d photo(s)", tc.count)) || !strings.Contains(body, `"My title"`) || strings.Contains(body, "B123") {
				t.Fatalf("preview = %q / %q / %q", title, label, body)
			}
			if tc.confirm != "" && !strings.Contains(title, p.Warning) {
				t.Fatalf("warning missing: %q", title)
			}
		})
	}
}

func TestPhotoUploadsKeepOneBasedTelegramOrder(t *testing.T) {
	tr, f := photoEdgeTurn(t)
	p := &approval{Nonce: "upload", RequestID: "B123", Proposal: agent.Proposal{Kind: "append_photos", Title: "My title", Cover: 1}, Files: []string{"picA", "picB"}}
	if err := tr.appendPhotos(p); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if f.attempts != 0 {
			t.Fatal("attached without confirmation")
		}
		if err := tr.appendPhotos(p); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for _, call := range f.calls {
		if call.tool == "tentura_request_media_stage" {
			names = append(names, call.args["file"].(map[string]any)["name"].(string))
		}
	}
	if !slices.Equal(names, []string{"photo-1.jpg", "photo-2.jpg"}) || !slices.Equal(f.downloads, []string{"picA", "picB"}) || f.attempts != 1 {
		t.Fatalf("names = %v, downloads = %v, append attempts = %d", names, f.downloads, f.attempts)
	}
}

func TestPhotoUploadsRejectInvalidOrDuplicateStagedIDs(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		files     []string
	}{
		{"refused", `{"request_id":"B123","image_id":"new1","code":"refused"}`, []string{"picA"}},
		{"wrong request", `{"request_id":"other","image_id":"new1"}`, []string{"picA"}},
		{"malformed", `{`, []string{"picA"}},
		{"empty ID", `{"request_id":"B123"}`, []string{"picA"}},
		{"duplicate ID", `{"request_id":"B123","image_id":"new1"}`, []string{"picA", "picB"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, f := photoEdgeTurn(t)
			f.replies["tentura_request_media_stage"] = tc.raw
			f.replies["tentura_request_media_append"] = `{"request_id":"B123"}`
			p := &approval{RequestID: "B123", Proposal: agent.Proposal{Title: "My title"}, Files: tc.files}
			if len(p.Files) > 1 {
				if err := tr.appendPhotos(p); err != nil {
					t.Fatal(err)
				}
			}
			if err := tr.appendPhotos(p); err != nil {
				t.Fatal(err)
			}
			for _, call := range f.calls {
				if call.tool == "tentura_request_media_append" {
					t.Fatal("attached an unverified upload")
				}
			}
			if f.text != "Upload stopped. No photos attached. Check private uploads and available space in Tentura." {
				t.Fatalf("reply = %q", f.text)
			}
		})
	}
}

func TestPhotoAttachmentFailsClosedAndPreservesDefaultCover(t *testing.T) {
	for _, tc := range []struct {
		name, raw, confirmation string
		want                    string
	}{
		{"success", `{"request_id":"B123"}`, "", `Added 2 photo(s) to "My title".`},
		{"refused", `{"request_id":"B123","code":"refused"}`, "", "Attachment not confirmed."},
		{"wrong request", `{"request_id":"other"}`, "", "Attachment not confirmed."},
		{"missing confirmation ID", `{"code":"confirmation_required"}`, "", "Attachment not confirmed."},
		{"repeated confirmation", `{"code":"confirmation_required","operation_id":"again"}`, "confirmed", "Attachment not confirmed."},
		{"unrelated operation", `{"code":"refused","operation_id":"other"}`, "", "Attachment not confirmed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, f := photoEdgeTurn(t)
			f.replies["tentura_request_media_append"] = tc.raw
			p := &approval{Nonce: "upload", RequestID: "B123", Proposal: agent.Proposal{Title: "My title"}, Staged: []string{"new1", "new2"}, Confirmation: tc.confirmation}
			if err := tr.attachStaged(p); err != nil {
				t.Fatal(err)
			}
			if tr.Pending != nil || !strings.HasPrefix(f.text, tc.want) || len(f.calls) != 1 {
				t.Fatalf("pending = %#v, reply = %q, calls = %v", tr.Pending, f.text, f.calls)
			}
			if _, present := f.calls[0].args["cover_image_id"]; present {
				t.Fatal("default cover replaced the existing cover")
			}
		})
	}
}
