package app

import (
	"encoding/json"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"html/template"
	"net/http"
	"time"
)

func (t *turn) start() error {
	if t.Token.Access != "" {
		return t.say(help)
	}
	s, v := t.links.Start(t.user, time.Now())
	if s == "" {
		return t.say("Too many pending connections. Please try later.")
	}
	return t.say("Link Tentura to chat and find people. Telegram receives your messages. Your messages, saved memories and relevant Tentura results may be shared with the configured AI provider. Only continue if you agree. Return here from the browser to finish.", telegram.Button{Label: "Connect Tentura", URL: t.api.Authorize(s, v)})
}

func (t *turn) finish(n string) error {
	if t.Token.Access != "" {
		return t.say(help)
	}
	code, v, ok := t.links.Take(t.user, n, time.Now())
	if !ok {
		return t.say("Invalid or expired link. Use /connect in the original chat.")
	}
	tok, err := t.api.Exchange(t.ctx, code, v)
	if err != nil {
		return err
	}
	t.state = state{Token: tok}
	if err = t.save(); err != nil {
		_ = t.api.Revoke(t.ctx, tok.Refresh)
		return err
	}
	return t.say("Tentura connected.\n" + help)
}

func (t *turn) disconnect() error {
	t.links.Cancel(t.user)
	tok := t.Token.Refresh
	t.state = state{}
	if err := t.save(); err != nil {
		return err
	}
	if tok != "" && t.api.Revoke(t.ctx, tok) != nil {
		return t.say("Local data erased. Revocation could not be verified. Revoke the grant in Tentura settings.")
	}
	return t.say("Disconnected. Local memories and chat context erased. Telegram chat history is separate.")
}

const ClientPath = "/oauth/client.json"
const CallbackPath = "/oauth/callback"

var finishPage = template.Must(template.New("return").Parse(`<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><title>Tentura</title><h1>Finish connecting</h1><p>Return to your own Telegram chat and press Start. Never forward this link.</p><a href="{{.}}">Return to Telegram</a>`))

func (a *App) HTTP() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET "+ClientPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": a.public + ClientPath, "client_name": "Tentura Assistant", "redirect_uris": []string{a.public + CallbackPath}, "token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
	})
	mux.HandleFunc("GET "+CallbackPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		q := r.URL.Query()
		var nonce string
		if r.Method == "GET" && len(q["state"]) == 1 && len(q["code"]) == 1 && len(q["iss"]) == 1 && q.Get("iss") == a.issuer && !q.Has("error") {
			nonce = a.links.Return(q.Get("state"), q.Get("code"), time.Now())
		}
		if nonce == "" {
			http.Error(w, "Connection failed. Start again in Telegram with /connect.", 400)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = finishPage.Execute(w, "https://t.me/"+a.username+"?start="+nonce)
	})
	return mux
}
