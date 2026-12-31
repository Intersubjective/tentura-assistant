package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/tentura"
	"golang.org/x/net/html"
)

const origin = "https://dev.tentura.io"
const local = "http://127.0.0.1:38764"
const redirect = local + "/oauth/callback"

// The browser never follows external redirects or visits a real Telegram URL.
type browser struct {
	*http.Client
	name string
}

func newBrowser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{&http.Client{Timeout: 20 * time.Second, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, "botqa" + rand.Text()[:12]}
}

func (b *browser) request(path string, data any) ([]byte, string, error) {
	method, body, kind := "GET", "", "application/json"
	if data != nil {
		method = "POST"
		if v, ok := data.(url.Values); ok {
			body = v.Encode()
			kind = "application/x-www-form-urlencoded"
		} else {
			raw, _ := json.Marshal(data)
			body = string(raw)
		}
	}
	for {
		req, err := http.NewRequest(method, origin+path, strings.NewReader(body))
		if err != nil {
			return nil, "", errors.New("bad QA request")
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", kind)
		res, err := b.Do(req)
		if err != nil {
			return nil, "", errors.New("dev connection failed")
		}
		if res.StatusCode == http.StatusTooManyRequests {
			delay := retryAfter(res.Header.Get("Retry-After"), time.Now())
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			time.Sleep(delay)
			continue
		}
		if res.StatusCode >= 400 {
			res.Body.Close()
			return nil, "", fmt.Errorf("%s: HTTP %d", req.URL.Path, res.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		res.Body.Close()
		return raw, res.Header.Get("Location"), err
	}
}

func retryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return time.Second
}

func (b *browser) register() (*tentura.Client, error) {
	_, _, err := b.request("/api/v2/auth/email/test-login", map[string]string{"email": b.name + "@example.test"})
	if err != nil {
		return nil, err
	}
	// This is the public registration of the loopback client, not a grant.
	cache := os.Getenv("TESTER_PUBLIC_ID_FILE")
	if id, err := os.ReadFile(cache); err == nil && len(id) > 0 {
		return tentura.NewDevTester(string(id)), nil
	}
	raw, _, err := b.request("/oauth/register", map[string]any{"client_name": "Tentura QA Tester", "redirect_uris": []string{redirect}})
	if err != nil {
		return nil, err
	}
	var v struct {
		ID string `json:"client_id"`
	}
	if json.Unmarshal(raw, &v) != nil || v.ID == "" {
		return nil, errors.New("registration failed")
	}
	if cache != "" {
		if err := os.WriteFile(cache, []byte(v.ID), 0600); err != nil {
			return nil, err
		}
	}
	return tentura.NewDevTester(v.ID), nil
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func (b *browser) connect(auth string, callback http.Handler) (string, error) {
	if !strings.HasPrefix(auth, origin+"/oauth/authorize?") {
		return "", errors.New("missing authorization button")
	}
	path := strings.TrimPrefix(auth, origin)
	var form any
	for range 8 {
		raw, loc, err := b.request(path, form)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(loc, redirect+"?") {
			w := httptest.NewRecorder()
			callback.ServeHTTP(w, httptest.NewRequest("GET", loc, nil))
			if w.Code != 200 {
				return "", errors.New("callback failed")
			}
			doc, _ := html.Parse(w.Body)
			for n := range doc.Descendants() {
				if n.Data == "a" {
					u, e := url.Parse(attr(n, "href"))
					if e == nil && u.Query().Get("start") != "" {
						return u.Query().Get("start"), nil
					}
				}
			}
			break
		}
		if loc != "" {
			path = strings.TrimPrefix(loc, origin)
			if !strings.HasPrefix(path, "/oauth/") {
				break
			}
			form = nil
			continue
		}
		doc, _ := html.Parse(bytes.NewReader(raw))
		f := url.Values{}
		path = ""
		for n := range doc.Descendants() {
			name := attr(n, "name")
			switch n.Data {
			case "form":
				path = attr(n, "action")
			case "input":
				if name != "" && (attr(n, "type") == "hidden" || name == "scope") {
					if name == "scope" {
						f.Add(name, attr(n, "value"))
					} else {
						f.Set(name, attr(n, "value"))
					}
				}
			case "option":
				for _, a := range n.Attr {
					if a.Key == "selected" {
						f.Set(attr(n.Parent, "name"), attr(n, "value"))
					}
				}
			}
		}
		switch path {
		case "/oauth/authorize/profile":
			f.Set("displayName", b.name)
			f.Set("discoverability", "false")
		case "/oauth/authorize/decision":
			f.Set("decision", "approve")
		default:
			return "", errors.New("unexpected dev consent form")
		}
		form = f
	}
	return "", errors.New("dev OAuth did not complete")
}
