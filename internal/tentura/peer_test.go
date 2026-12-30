package tentura

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

// The Dart fixture issues a disposable DCR client and an actual PKCE code.
// Keep the registered resource URI while routing traffic over loopback.
type localPeer string

func (p localPeer) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Scheme = "http"
	r.URL.Host = string(p)
	return http.DefaultTransport.RoundTrip(r)
}

func TestTenturaPeer(t *testing.T) {
	if os.Getenv("PEER_ENDPOINT") == "" {
		t.Skip("requires Tentura fixture")
	}
	peer, err := url.Parse(os.Getenv("PEER_ENDPOINT"))
	if err != nil || peer.Hostname() != "127.0.0.1" {
		t.Fatal("invalid peer")
	}
	c, err := New("https://tentura.test", testID, os.Getenv("PEER_REDIRECT"))
	if err != nil {
		t.Fatal(err)
	}
	c.clientID = os.Getenv("PEER_ID")
	c.http.Transport = localPeer(peer.Host)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	tok, err := c.Exchange(ctx, os.Getenv("PEER_CODE"), "a-public-client-test-verifier-with-43-characters")
	if err != nil {
		t.Fatal("exchange", err)
	}
	tok, err = c.Refresh(ctx, tok.Refresh)
	if err != nil {
		t.Fatal("refresh", err)
	}
	call := func(tool string, args map[string]any) map[string]any {
		raw, err := c.Call(ctx, tok.Access, tool, args)
		if err != nil {
			t.Fatal(tool, err)
		}
		var o map[string]any
		if json.Unmarshal(raw, &o) != nil {
			t.Fatal(tool, "invalid JSON")
		}
		if code := o["code"]; code != nil && code != "confirmation_required" {
			t.Fatal(tool, code)
		}
		t.Log(tool, "ok")
		return o
	}
	call("tentura_field_search", map[string]any{"query": "solar", "limit": 5})
	call("tentura_request_search", map[string]any{"query": "garden", "limit": 5})
	call("tentura_inbox", map[string]any{"status": "needsMe", "limit": 5})
	draft := call("tentura_request_draft", map[string]any{"title": "Test garden", "description": "Help in garden", "operation_id": "create_garden"})
	id, ok := draft["request_id"].(string)
	if !ok || id == "" {
		t.Fatal("missing draft ID")
	}
	detail := call("tentura_request_get", map[string]any{"request_id": id})
	for k, v := range map[string]string{"title": "Test garden", "description": "Help in garden"} {
		field, _ := detail[k].(map[string]any)
		if field["text"] != v || field["by"] != "self" {
			t.Fatal(k, "unexpected shape", field["by"])
		}
	}
	args := map[string]any{"request_id": id, "operation_id": "publish_garden"}
	result := call("tentura_request_publish", args)
	if result["code"] != "confirmation_required" || result["operation_id"] != "publish_garden" || result["summary"] == nil {
		t.Fatal("missing confirmation for all_outward grant")
	}
	args["operation_id"] = result["operation_id"]
	args["confirm"] = true
	result = call("tentura_request_publish", args)
	if result["request_id"] != id {
		t.Fatal("not published")
	}
	photo := func(level uint8) string {
		var pic bytes.Buffer
		img := image.NewGray(image.Rect(0, 0, 8, 8))
		img.SetGray(2, 2, color.Gray{Y: level})
		if err := jpeg.Encode(&pic, img, nil); err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(pic.Bytes())
	}
	encoded := []string{photo(0), photo(255)}
	if encoded[0] == encoded[1] {
		t.Fatal("indistinguishable test photos")
	}
	media := call("tentura_request_state", map[string]any{"request_id": id, "expand": []string{"media"}, "media_limit": 10})
	if media["media"].(map[string]any)["canAppendPhotos"] != true {
		t.Fatal("missing append support")
	}
	ids := []string{}
	for i, op := range []string{"stage_first", "stage_second"} {
		staged := call("tentura_request_media_stage", map[string]any{"request_id": id, "operation_id": op, "file": map[string]any{"name": "photo.jpg", "mime_type": "image/jpeg", "base64": encoded[i]}})
		ids = append(ids, staged["image_id"].(string))
	}
	attach := map[string]any{"request_id": id, "operation_id": "attach_photos", "image_ids": ids, "cover_image_id": ids[0]}
	if call("tentura_request_media_append", attach)["code"] != "confirmation_required" {
		t.Fatal("missing photo challenge")
	}
	attach["confirm"] = true
	if call("tentura_request_media_append", attach)["request_id"] != id {
		t.Fatal("not attached")
	}
	if call("tentura_request_cover", map[string]any{"request_id": id})["base64"] != encoded[0] {
		t.Fatal("wrong cover bytes")
	}
	if err = c.Revoke(ctx, tok.Refresh); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Call(ctx, tok.Access, "tentura_inbox", map[string]any{"status": "needsMe"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("revoked access", err)
	}
}
