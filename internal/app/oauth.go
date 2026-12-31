package app

import (
	"encoding/json"
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
	"html/template"
	"net/http"
	"time"
)

func (t *turn) start() error {
	if t.Token.Access != "" {
		return t.showHelp()
	}
	s, v := t.links.StartLocalized(t.user, time.Now(), bool(t.language))
	if s == "" {
		return t.say(t.tr("Too many pending connections. Please try later.", "Слишком много подключений. Попробуйте позже."))
	}
	return t.say(t.tr("Link Tentura to chat and find people. Telegram receives your messages. Your messages, saved memories and relevant Tentura results may be shared with the configured AI provider. Only continue if you agree. Return here from the browser to finish.", "Подключите Tentura для общения и поиска людей. Telegram получает ваши сообщения. Сообщения, память и подходящие результаты из Tentura могут передаваться провайдеру ИИ. Продолжайте только с вашего согласия. После подключения вернитесь из браузера в этот чат."), telegram.Button{Label: t.tr("Connect Tentura", "Подключить Tentura"), URL: t.api.Authorize(s, v)})
}

func (t *turn) finish(n string) error {
	if t.Token.Access != "" {
		return t.showHelp()
	}
	code, v, ok := t.links.Take(t.user, n, time.Now())
	if !ok {
		return t.say(t.tr("Invalid or expired link. Use /connect in the original chat.", "Ссылка неверна или устарела. Нажмите /connect в исходном чате."))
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
	return t.say(t.tr("Tentura connected.\n", "Tentura подключена.\n") + t.tr(help, helpRU))
}

func (t *turn) disconnect() error {
	t.links.Cancel(t.user)
	tok := t.Token.Refresh
	t.state = state{}
	if err := t.save(); err != nil {
		return err
	}
	if tok != "" && t.api.Revoke(t.ctx, tok) != nil {
		return t.say(t.tr("Local data erased. Revocation could not be verified. Revoke the grant in Tentura settings.", "Локальные данные удалены. Не удалось проверить отзыв доступа. Отзовите доступ в настройках Tentura."))
	}
	return t.say(t.tr("Disconnected. Local memories and chat context erased. Telegram chat history is separate.", "Tentura отключена. Локальная память и контекст удалены. История чата Telegram хранится отдельно."))
}

const ClientPath = "/oauth/client.json"
const CallbackPath = "/oauth/callback"

var finishPage = template.Must(template.New("return").Parse(`<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><title>Tentura</title><h1>{{.Title}}</h1><p>{{.Info}}</p><a href="{{.URL}}">{{.Back}}</a>`))

func (a *App) HTTP() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET "+ClientPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": a.public + ClientPath, "client_name": "Tentura Assistant", "scope": tentura.Scopes, "redirect_uris": []string{a.public + CallbackPath}, "token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
	})
	mux.HandleFunc("GET "+CallbackPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		q := r.URL.Query()
		l := language(a.links.Russian(q.Get("state")))
		var nonce string
		if r.Method == "GET" && len(q["state"]) == 1 && len(q["code"]) == 1 && len(q["iss"]) == 1 && q.Get("iss") == a.issuer && !q.Has("error") {
			nonce = a.links.Return(q.Get("state"), q.Get("code"), time.Now())
		}
		if nonce == "" {
			http.Error(w, l.tr("Connection failed. Start again in Telegram with /connect.", "Подключение не удалось. Начните заново в Telegram: /connect."), 400)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = finishPage.Execute(w, map[string]string{"URL": "https://t.me/" + a.username + "?start=" + nonce, "Title": l.tr("Finish connecting", "Завершите подключение"), "Info": l.tr("Return to your own Telegram chat and press Start. Never forward this link.", "Вернитесь в свой чат Telegram и нажмите «Старт». Никому не передавайте эту ссылку."), "Back": l.tr("Return to Telegram", "Вернуться в Telegram")})
	})
	return mux
}
