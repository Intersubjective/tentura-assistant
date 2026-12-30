package telegram

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

func TestLargestPhotoFileIDSelection(t *testing.T) {
	for _, tt := range []struct {
		name   string
		photos []models.PhotoSize
		want   string
	}{
		{"empty", nil, ""},
		{"missing IDs", []models.PhotoSize{{FileSize: 999}}, ""},
		{"first usable even with negative size", []models.PhotoSize{{FileID: "valid", FileSize: -1}}, "valid"},
		{"size before area", []models.PhotoSize{{FileID: "big-area", FileSize: 1, Width: 100, Height: 100}, {FileID: "big-file", FileSize: 2, Width: 1, Height: 1}}, "big-file"},
		{"area breaks size tie", []models.PhotoSize{{FileID: "small", Width: 1, Height: 1}, {FileID: "large", Width: 2, Height: 2}}, "large"},
		{"first wins exact tie", []models.PhotoSize{{FileID: "first", Width: 2, Height: 2}, {FileID: "second", Width: 2, Height: 2}}, "first"},
		{"ignore blank ID", []models.PhotoSize{{FileID: "valid", FileSize: 1}, {FileSize: 999}}, "valid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := largestPhotoFileID(tt.photos); got != tt.want {
				t.Fatalf("largest photo = %q; want %q", got, tt.want)
			}
		})
	}
}

func TestSafePhotoPathSegments(t *testing.T) {
	for _, path := range []string{"file.jpg", "photos/ABC_123-4.jpg", "a/.../b", ".hidden/..name", "a./b.."} {
		if !safePhotoPath(path) {
			t.Errorf("safe path rejected: %q", path)
		}
	}
	for _, path := range []string{"", "/a", "a/", "a//b", ".", "..", "a/./b", "a/../b", "a\\b", "a b", "a\nb", "a?b", "a#b", "a%2fb", "a:b", "é.jpg", string([]byte{255})} {
		if safePhotoPath(path) {
			t.Errorf("unsafe path accepted: %q", path)
		}
	}
}

func TestValidatePhotoUploadBoundariesAndErrorOrder(t *testing.T) {
	for _, tt := range []struct {
		name    string
		user    int64
		data    []byte
		caption string
		want    string
	}{
		{"recipient first", 0, nil, string([]byte{255}), "telegram: recipient must be a private user"},
		{"encoding before data", 42, nil, string([]byte{255}), "telegram: caption must be valid UTF-8"},
		{"caption before data", 42, nil, strings.Repeat("🙂", 513), "telegram: caption exceeds 1024 UTF-16 units"},
		{"empty data", 42, nil, "", "telegram: photo must contain 1 byte to 5 MiB"},
		{"oversized data", 42, make([]byte, maxPhotoBytes+1), "", "telegram: photo must contain 1 byte to 5 MiB"},
		{"exact supplementary limit", 42, []byte{1}, strings.Repeat("🙂", 512), ""},
		{"exact mixed limit", 42, []byte{1}, strings.Repeat("a", 1022) + "🙂", ""},
		{"exact data limit", 42, make([]byte, maxPhotoBytes), "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePhotoUpload(tt.user, tt.data, tt.caption)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Fatalf("validation error = %q; want %q", got, tt.want)
			}
		})
	}
}

func TestEventStreamExpiresInArrivalOrderAndStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var got []int64
	stream := eventStream{ctx: ctx, handle: func(_ context.Context, e Event) {
		got = append(got, e.ID)
		cancel()
	}}
	past := time.Now().Add(-time.Second)
	stream.pending = []*pendingAlbum{
		{user: 42, firstID: 1, deadline: past},
		{user: 43, firstID: 2, deadline: past.Add(-time.Second)},
	}
	stream.expire()
	if !reflect.DeepEqual(got, []int64{1}) || len(stream.pending) != 1 {
		t.Fatalf("expiration after cancellation: IDs=%v, pending=%d", got, len(stream.pending))
	}
}

func TestEventStreamWaitUsesEarliestDeadline(t *testing.T) {
	stream := eventStream{ctx: t.Context()}
	if got := stream.wait(); got != time.Hour {
		t.Fatalf("idle wait = %v", got)
	}
	stream.pending = []*pendingAlbum{{deadline: time.Now().Add(time.Hour)}, {deadline: time.Now().Add(time.Minute)}}
	if got := stream.wait(); got <= 0 || got > time.Minute {
		t.Fatalf("album wait = %v", got)
	}
}
