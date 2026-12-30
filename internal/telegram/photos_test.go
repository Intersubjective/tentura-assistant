package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func photoUpdate(id int, user int64, message int, group, file, caption string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"chat":{"id":%d,"type":"private"},"from":{"id":%d},"media_group_id":%q,"caption":%q,"photo":[{"file_id":"small","width":10,"height":10,"file_size":10},{"file_id":%q,"width":100,"height":100,"file_size":100}]}}`, id, message, user, user, group, caption, file)
}

func TestPhotoEventPrivacyAndCaption(t *testing.T) {
	var update models.Update
	if err := json.Unmarshal([]byte(photoUpdate(1, 42, 10, "", "large", "/caption")), &update); err != nil {
		t.Fatal(err)
	}
	got, ok := messageEvent(update.Message)
	want := Event{User: 42, Text: "/caption", Photos: &Album{FileIDs: []string{"large"}}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("photo event = %#v, %v", got, ok)
	}
	// Event remains usable as a map key despite carrying multiple file IDs.
	_ = map[Event]bool{got: true}
	for _, mutate := range []func(*models.Message){
		func(m *models.Message) { m.Chat.Type = models.ChatTypeGroup },
		func(m *models.Message) { m.From.ID = 43 },
		func(m *models.Message) { m.From.IsBot = true },
		func(m *models.Message) { m.SenderChat = &models.Chat{} },
		func(m *models.Message) { m.BusinessConnectionID = "business" },
		func(m *models.Message) { m.Photo = nil; m.Document = &models.Document{} },
	} {
		var u models.Update
		_ = json.Unmarshal([]byte(photoUpdate(1, 42, 10, "", "large", "/caption")), &u)
		mutate(u.Message)
		if _, ok := messageEvent(u.Message); ok {
			t.Error("unsupported photo accepted")
		}
	}
}

func TestAlbumOrderingDedupAndFlushBeforeText(t *testing.T) {
	updates := []string{photoUpdate(10, 42, 30, "album", "third", ""), photoUpdate(11, 42, 10, "album", "first", "/not-a-command"), photoUpdate(12, 42, 10, "album", "first", "/not-a-command"), photoUpdate(13, 42, 20, "album", "second", "")}
	updates = append(updates, `{"update_id":14,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"next"}}`)
	b := localBot(t, &fakeAPI{batches: []string{"[" + strings.Join(updates, ",") + "]"}})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var got []Event
	b.Run(ctx, func(_ context.Context, e Event) {
		got = append(got, e)
		if e.ID == 14 {
			cancel()
		}
	})
	want := []Event{{ID: 10, User: 42, Text: "/not-a-command", Photos: &Album{FileIDs: []string{"first", "second", "third"}}}, {ID: 14, User: 42, Text: "next"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v; want %#v", got, want)
	}
}

func TestAlbumDebounceAndSinglePhoto(t *testing.T) {
	b := localBot(t, &fakeAPI{batches: []string{"[" + photoUpdate(1, 42, 1, "", "single", "single caption") + "," + photoUpdate(2, 42, 2, "group", "album", "") + "]"}})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	started := time.Now()
	var got []Event
	b.Run(ctx, func(gotCtx context.Context, e Event) {
		if gotCtx != ctx {
			t.Error("handler does not use Run context")
		}
		got = append(got, e)
		if e.ID == 1 && time.Since(started) > time.Second {
			t.Error("single photo was delayed")
		}
		if e.ID == 2 {
			if time.Since(started) < time.Second {
				t.Error("album flushed before debounce")
			}
			cancel()
		}
	})
	if len(got) != 2 || got[1].Photos == nil {
		t.Fatalf("events = %#v", got)
	}
}

func TestAlbumLimitAndCallbackFlush(t *testing.T) {
	var updates []string
	for i := 1; i <= 12; i++ {
		updates = append(updates, photoUpdate(i, 42, i, "group", fmt.Sprint(i), ""))
	}
	updates = append(updates, `{"update_id":13,"callback_query":{"id":"cb","from":{"id":42},"message":{"date":1,"chat":{"id":42,"type":"private"}},"data":"next"}}`)
	f := &fakeAPI{batches: []string{"[" + strings.Join(updates, ",") + "]"}}
	b := localBot(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var got []Event
	b.Run(ctx, func(_ context.Context, e Event) {
		got = append(got, e)
		if e.Callback != "" {
			cancel()
		}
	})
	if len(got) != 2 || got[0].Photos == nil || len(got[0].Photos.FileIDs) != 10 || got[1].Callback != "next" {
		t.Fatalf("events = %#v", got)
	}
}

func jpegBytes(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type photoTransport func(*http.Request) (*http.Response, error)

func (f photoTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func downloadBot(t *testing.T, path string, size int, status int, data []byte) (*Bot, *int) {
	t.Helper()
	calls := new(int)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getFile") {
			fmt.Fprintf(w, `{"ok":true,"result":{"file_path":%q,"file_size":%d}}`, path, size)
			return
		}
		*calls++
		if status == 302 {
			w.Header().Set("Location", "https://untrusted.invalid/secret")
		}
		w.WriteHeader(status)
		_, _ = w.Write(data)
	}))
	t.Cleanup(s.Close)
	b, err := newBot(testToken, tgbot.WithServerURL(s.URL))
	if err != nil {
		t.Fatal(err)
	}
	b.downloadClient = &http.Client{Transport: photoTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.telegram.org" || r.URL.Path != "/file/bot"+testToken+"/"+path {
			t.Errorf("unsafe download URL: %s", r.URL.Redacted())
		}
		local := r.Clone(r.Context())
		u := *r.URL
		local.URL = &u
		local.URL.Scheme = "http"
		local.URL.Host = strings.TrimPrefix(s.URL, "http://")
		return s.Client().Transport.RoundTrip(local)
	})}
	return b, calls
}

func TestDownloadPhotoBoundedJPEGAndSafePath(t *testing.T) {
	data := jpegBytes(t)
	for _, tt := range []struct {
		name, path   string
		size, status int
		data         []byte
		ok           bool
		downloads    int
	}{
		{"jpeg", "photos/file.jpg", len(data), 200, data, true, 1},
		{"unknown size", "photos/file.jpg", 0, 200, data, true, 1},
		{"oversize metadata", "photos/file.jpg", 5<<20 + 1, 200, data, false, 0},
		{"oversize body", "photos/file.jpg", 0, 200, bytes.Repeat([]byte("x"), 5<<20+1), false, 1},
		{"not JPEG", "photos/file.jpg", 0, 200, []byte("not jpeg"), false, 1},
		{"redirect", "photos/file.jpg", 0, 302, data, false, 1},
		{"http error", "photos/file.jpg", 0, 500, data, false, 1},
		{"traversal", "../file.jpg", 0, 200, data, false, 0},
		{"absolute", "https://evil.invalid/x", 0, 200, data, false, 0},
		{"escaped traversal", "photos/%2e%2e/x", 0, 200, data, false, 0},
		{"query", "photos/x?token=bad", 0, 200, data, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, calls := downloadBot(t, tt.path, tt.size, tt.status, tt.data)
			got, err := b.DownloadPhoto(t.Context(), "file-id")
			if (err == nil) != tt.ok {
				t.Fatalf("DownloadPhoto error = %v", err)
			}
			if tt.ok && !bytes.Equal(got, data) {
				t.Error("JPEG changed")
			}
			if err != nil && (got != nil || strings.Contains(err.Error(), testToken)) {
				t.Error("unsafe failure")
			}
			if *calls != tt.downloads {
				t.Errorf("downloads=%d, want %d", *calls, tt.downloads)
			}
		})
	}
}

func TestSendPhotoMultipartAndNoRetries(t *testing.T) {
	data := jpegBytes(t)
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasSuffix(r.URL.Path, "/sendPhoto") {
			t.Errorf("unexpected method: %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			t.Error(err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		file, header, err := r.FormFile("photo")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		got, _ := io.ReadAll(file)
		if !bytes.Equal(got, data) || header.Filename == "" || r.FormValue("chat_id") != "42" || r.FormValue("caption") != "*literal*" || r.FormValue("parse_mode") != "" {
			t.Error("invalid multipart photo")
		}
		fmt.Fprintf(w, `{"ok":false,"error_code":429,"description":%q,"parameters":{"retry_after":1}}`, testToken)
	}))
	defer s.Close()
	b, err := newBot(testToken, tgbot.WithServerURL(s.URL))
	if err != nil {
		t.Fatal(err)
	}
	err = b.SendPhoto(t.Context(), 42, data, "*literal*")
	if err == nil || strings.Contains(err.Error(), testToken) || calls != 1 {
		t.Fatalf("error=%v, attempts=%d", err, calls)
	}
	for _, tt := range []struct {
		user    int64
		data    []byte
		caption string
	}{{0, data, ""}, {42, nil, ""}, {42, data, strings.Repeat("a", 1025)}, {42, data, string([]byte{255})}} {
		if err := b.SendPhoto(t.Context(), tt.user, tt.data, tt.caption); err == nil {
			t.Error("invalid upload accepted")
		}
	}
	if calls != 1 {
		t.Error("invalid upload reached API")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.SendPhoto(ctx, 42, data, ""); err != context.Canceled {
		t.Errorf("canceled upload: %v", err)
	}
	if _, err := b.DownloadPhoto(ctx, "id"); err != context.Canceled {
		t.Errorf("canceled download: %v", err)
	}
}

func TestAlbumBufferBoundAndUserIsolation(t *testing.T) {
	var updates []string
	for i := 1; i <= maxPendingAlbums+1; i++ {
		updates = append(updates, photoUpdate(i, int64(i), i, "group", fmt.Sprint(i), ""))
	}
	last := maxPendingAlbums + 1
	updates = append(updates, fmt.Sprintf(`{"update_id":999,"message":{"chat":{"id":%d,"type":"private"},"from":{"id":%d},"text":"next"}}`, last, last))
	b := localBot(t, &fakeAPI{batches: []string{"[" + strings.Join(updates, ",") + "]"}})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var got []Event
	b.Run(ctx, func(_ context.Context, e Event) {
		got = append(got, e)
		if e.ID == 999 {
			cancel()
		}
	})
	if len(got) != 3 || got[0].User != 1 || got[0].Photos == nil || got[1].User != int64(last) || got[1].Photos == nil || got[2].Text != "next" {
		t.Fatalf("buffer eviction or same-user flush: %#v", got)
	}
}

func TestAlbumTimerDoesNotOverlapHandlerOrSurviveRun(t *testing.T) {
	f := &fakeAPI{batches: []string{"[" + photoUpdate(1, 42, 1, "group", "photo", "") + `,{"update_id":2,"message":{"chat":{"id":43,"type":"private"},"from":{"id":43},"text":"block"}}]`}}
	b := localBot(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	entered, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		b.Run(ctx, func(ctx context.Context, e Event) {
			if e.ID != 2 {
				t.Error("album overlapped handler or flushed on cancellation")
				return
			}
			close(entered)
			<-ctx.Done()
		})
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("no blocking event")
	}
	// The timer expires while an unrelated handler is active, but cannot run.
	select {
	case <-time.After(albumDebounce + 100*time.Millisecond):
	case <-ctx.Done():
		t.Fatal("handler setup timed out")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not join workers")
	}
	f.mu.Lock()
	f.batches = []string{`[{"update_id":3,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"restart"}}]`}
	f.mu.Unlock()
	next, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	count := 0
	b.Run(next, func(_ context.Context, e Event) {
		count++
		if e.ID != 3 || e.Photos != nil {
			t.Errorf("pending album survived Run: %#v", e)
		}
		stop()
	})
	if count != 1 {
		t.Errorf("restart events=%d", count)
	}
}

func TestAlbumGroupChangeAndSinglePhotoFlush(t *testing.T) {
	updates := []string{photoUpdate(1, 42, 5, "old", "old", ""), photoUpdate(2, 42, 7, "new", "new", ""), photoUpdate(3, 42, 9, "", "single", "")}
	b := localBot(t, &fakeAPI{batches: []string{"[" + strings.Join(updates, ",") + "]"}})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var got []Event
	b.Run(ctx, func(_ context.Context, e Event) {
		got = append(got, e)
		if e.ID == 3 {
			cancel()
		}
	})
	if len(got) != 3 {
		t.Fatalf("events = %#v", got)
	}
	for i, file := range []string{"old", "new", "single"} {
		if got[i].ID != int64(i+1) || got[i].Photos == nil || !reflect.DeepEqual(got[i].Photos.FileIDs, []string{file}) {
			t.Fatalf("event = %#v", got[i])
		}
	}
}

func TestSendPhotoSuccess(t *testing.T) {
	data := jpegBytes(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			t.Error(err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if r.FormValue("caption") != "" {
			t.Error("unexpected caption")
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":123}}`)
	}))
	defer s.Close()
	b, err := newBot(testToken, tgbot.WithServerURL(s.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SendPhoto(t.Context(), 42, data, ""); err != nil {
		t.Fatal(err)
	}
}

func TestSendPhotoAcceptsPNG(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			t.Error(err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		file, _, err := r.FormFile("photo")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		got, _ := io.ReadAll(file)
		if !bytes.Equal(got, data.Bytes()) {
			t.Error("PNG upload changed")
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":123}}`)
	}))
	defer s.Close()
	b, err := newBot(testToken, tgbot.WithServerURL(s.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SendPhoto(t.Context(), 42, data.Bytes(), ""); err != nil {
		t.Fatal(err)
	}
}

func TestAlbumDeduplicatesFileIDsAndKeepsEarliestTenMessages(t *testing.T) {
	var updates []string
	// Reverse delivery order, plus a repeated file under another message ID.
	for i := 12; i >= 1; i-- {
		updates = append(updates, photoUpdate(13-i, 42, i, "group", fmt.Sprint(i), ""))
	}
	updates = append(updates, photoUpdate(13, 42, 99, "group", "1", ""))
	updates = append(updates, `{"update_id":14,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"done"}}`)
	b := localBot(t, &fakeAPI{batches: []string{"[" + strings.Join(updates, ",") + "]"}})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var album Event
	b.Run(ctx, func(_ context.Context, e Event) {
		if e.Photos != nil {
			album = e
		} else {
			cancel()
		}
	})
	var want []string
	for i := 1; i <= 10; i++ {
		want = append(want, fmt.Sprint(i))
	}
	if album.ID != 1 || album.Photos == nil || !reflect.DeepEqual(album.Photos.FileIDs, want) {
		t.Fatalf("album=%#v", album)
	}
}

func TestPhotoSelectsLargestVariantRegardlessOfOrder(t *testing.T) {
	var update models.Update
	_ = json.Unmarshal([]byte(photoUpdate(1, 42, 1, "", "large", "")), &update)
	update.Message.Photo = append(update.Message.Photo, models.PhotoSize{FileID: "medium", FileSize: 50, Width: 50, Height: 50})
	e, ok := messageEvent(update.Message)
	if !ok || !reflect.DeepEqual(e.Photos.FileIDs, []string{"large"}) {
		t.Fatalf("photo=%#v", e)
	}
}

func TestPrivateVoiceAndBoundedDownload(t *testing.T) {
	var update models.Update
	if err := json.Unmarshal([]byte(`{"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"voice":{"file_id":"id","duration":5,"file_size":42}}}`), &update); err != nil {
		t.Fatal(err)
	}
	e, ok := messageEvent(update.Message)
	if !ok || e.User != 42 || e.Voice == nil || *e.Voice != (Voice{"id", 5, 42}) {
		t.Fatal(e)
	}
	update.Message.Chat.Type = models.ChatTypeGroup
	if _, ok := messageEvent(update.Message); ok {
		t.Fatal("group accepted")
	}
	for _, tc := range []struct {
		path, data   string
		size, status int
		ok           bool
	}{
		{"voice/file.oga", "OggS...OpusHead", 15, 200, true},
		{"../unsafe", "OggS...OpusHead", 15, 200, false},
		{"voice/file.oga", "OggS...OpusHead", MaxMediaBytes + 1, 200, false},
		{"voice/file.oga", "bad", 3, 200, false},
		{"voice/file.oga", "OggS...OpusHead", 15, 302, false},
	} {
		bot, _ := downloadBot(t, tc.path, tc.size, tc.status, []byte(tc.data))
		data, err := bot.DownloadVoice(t.Context(), "id")
		if (err == nil) != tc.ok || tc.ok && string(data) != tc.data {
			t.Error(tc, err)
		}
	}
}
