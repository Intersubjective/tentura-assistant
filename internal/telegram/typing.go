package telegram

import (
	"context"
	"time"

	tgbot "github.com/go-telegram/bot"
	models "github.com/go-telegram/bot/models"
)

// Typing shows «is typing» to user until the returned function is called.
// Telegram drops the status after about five seconds, so it is repeated.
func (b *Bot) Typing(ctx context.Context, user int64) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			// The status is cosmetic: a failure must not affect the turn.
			_, _ = b.api.SendChatAction(ctx, &tgbot.SendChatActionParams{ChatID: user, Action: models.ChatActionTyping})
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
