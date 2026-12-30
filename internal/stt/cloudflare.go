// Package stt transcribes Telegram voice notes with Cloudflare Workers AI.
package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	endpoint, token string
	http            *http.Client
}

func New(account, token string) (*Client, error) {
	if !regexp.MustCompile("^[a-fA-F0-9]{32}$").MatchString(account) || token == "" {
		return nil, errors.New("set both CLOUDFLARE_ACCOUNT_ID and CLOUDFLARE_API_TOKEN for voice")
	}
	return &Client{
		endpoint: "https://api.cloudflare.com/client/v4/accounts/" + account + "/ai/run/@cf/openai/whisper-large-v3-turbo",
		token:    token,
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

var errSTT = errors.New("voice transcription failed")

func (c *Client) Transcribe(ctx context.Context, audio []byte, seconds int) (text string, err error) {
	body, err := json.Marshal(struct {
		Audio []byte `json:"audio"`
	}{audio})
	if err != nil {
		return "", errSTT
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errSTT
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	status := 0
	defer func() {
		slog.Info("voice transcription", "audio_seconds", seconds, "elapsed_ms", time.Since(start).Milliseconds(), "status", status, "success", err == nil)
	}()
	resp, err := c.http.Do(req)
	if err != nil {
		return "", errSTT
	}
	defer resp.Body.Close()
	status = resp.StatusCode
	if status != http.StatusOK {
		return "", errSTT
	}
	var out struct {
		Success bool
		Result  struct{ Text string }
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &out) != nil || !out.Success {
		return "", errSTT
	}
	text = strings.TrimSpace(out.Result.Text)
	if text == "" {
		return "", errSTT
	}
	return text, nil
}
