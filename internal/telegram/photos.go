package telegram

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const MaxMediaBytes = 5 << 20
const maxPhotoBytes = MaxMediaBytes

// DownloadPhoto resolves a Telegram file ID and downloads a JPEG of at most
// 5 MiB. Only Telegram's fixed HTTPS file endpoint is used; redirects, unsafe
// file paths, and arbitrary response text are never followed or exposed.
func (b *Bot) DownloadPhoto(ctx context.Context, fileID string) ([]byte, error) {
	data, err := b.downloadFile(ctx, fileID)
	if err == nil && !validJPEG(data) {
		return nil, errors.New("telegram: invalid JPEG")
	}
	return data, err
}

func (b *Bot) DownloadVoice(ctx context.Context, fileID string) ([]byte, error) {
	data, err := b.downloadFile(ctx, fileID)
	if err == nil && (!bytes.HasPrefix(data, []byte("OggS")) || !bytes.Contains(data[:min(len(data), 512)], []byte("OpusHead"))) {
		return nil, errors.New("telegram: expected Ogg Opus")
	}
	return data, err
}

func (b *Bot) downloadFile(ctx context.Context, fileID string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(fileID) == "" {
		return nil, errors.New("telegram: media file ID is required")
	}
	path, err := b.filePath(ctx, fileID)
	if err != nil {
		return nil, err
	}
	return b.downloadMedia(ctx, path)
}

func (b *Bot) filePath(ctx context.Context, fileID string) (string, error) {
	file, err := b.api.GetFile(ctx, &tgbot.GetFileParams{FileID: fileID})
	if err != nil || file == nil {
		return "", photoError(ctx, "get media failed")
	}
	if file.FileSize < 0 || file.FileSize > MaxMediaBytes || !safePhotoPath(file.FilePath) {
		return "", errors.New("telegram: invalid media metadata")
	}
	return file.FilePath, nil
}

func (b *Bot) downloadMedia(ctx context.Context, path string) ([]byte, error) {
	endpoint := "https://api.telegram.org/file/bot" + url.PathEscape(b.token) + "/" + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("telegram: invalid media request")
	}
	// Copy rather than mutate the shared client; callers may download concurrently.
	client := *b.downloadClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return nil, photoError(ctx, "download media failed")
	}
	defer response.Body.Close()
	return readMedia(ctx, response)
}

func readMedia(ctx context.Context, response *http.Response) ([]byte, error) {
	if response.StatusCode != http.StatusOK || response.ContentLength > MaxMediaBytes {
		return nil, errors.New("telegram: invalid media response")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxMediaBytes+1))
	if err != nil {
		return nil, photoError(ctx, "read media failed")
	}
	if len(data) == 0 || len(data) > MaxMediaBytes {
		return nil, errors.New("telegram: invalid media size")
	}
	return data, nil
}

// Restrict the entire path to nonempty ASCII segments before checking the
// two reserved traversal segments. Dots within ordinary names remain valid.
var photoPathPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)

func safePhotoPath(path string) bool {
	if !photoPathPattern.MatchString(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// validJPEG also bounds decoded dimensions before decoding untrusted images.
func validJPEG(data []byte) bool {
	if len(data) == 0 || len(data) > maxPhotoBytes {
		return false
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return false
	}
	_, err = jpeg.Decode(bytes.NewReader(data))
	return err == nil
}

// SendPhoto uploads up to 5 MiB of image bytes once as multipart/form-data with
// a literal, optional caption (at most 1024 UTF-16 units). Telegram validates
// the image format. It never retries a write.
func (b *Bot) SendPhoto(ctx context.Context, user int64, data []byte, caption string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePhotoUpload(user, data, caption); err != nil {
		return err
	}
	_, err := b.api.SendPhoto(ctx, &tgbot.SendPhotoParams{
		ChatID:  user,
		Photo:   &models.InputFileUpload{Filename: "photo", Data: bytes.NewReader(data)},
		Caption: caption,
	})
	if err != nil {
		return photoError(ctx, "send photo failed")
	}
	return nil
}

func validatePhotoUpload(user int64, data []byte, caption string) error {
	if user <= 0 {
		return errors.New("telegram: recipient must be a private user")
	}
	if !utf8.ValidString(caption) {
		return errors.New("telegram: caption must be valid UTF-8")
	}
	if utf16Units(caption) > 1024 {
		return errors.New("telegram: caption exceeds 1024 UTF-16 units")
	}
	if len(data) == 0 || len(data) > maxPhotoBytes {
		return errors.New("telegram: photo must contain 1 byte to 5 MiB")
	}
	return nil
}

func utf16Units(text string) int {
	units := 0
	for _, r := range text {
		units++
		if r > 0xffff {
			units++
		}
	}
	return units
}

func photoError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("telegram: " + message)
}
