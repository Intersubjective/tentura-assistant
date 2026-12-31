package telegram

import (
	"context"
	"sort"
	"time"

	"github.com/go-telegram/bot/models"
)

const (
	albumDebounce    = 1200 * time.Millisecond
	maxAlbumPhotos   = 10
	maxPendingAlbums = 64
)

type albumPhoto struct {
	message int
	fileID  string
	caption string
}

type pendingAlbum struct {
	language string
	user     int64
	group    string
	firstID  int64
	deadline time.Time
	photos   []albumPhoto
}

// add keeps only the ten earliest distinct messages and does not let duplicate
// deliveries extend the debounce window.
func (a *pendingAlbum) add(photo albumPhoto) {
	for _, existing := range a.photos {
		if existing.message == photo.message || existing.fileID == photo.fileID {
			return
		}
	}
	a.photos = append(a.photos, photo)
	sort.Slice(a.photos, func(i, j int) bool { return a.photos[i].message < a.photos[j].message })
	if len(a.photos) > maxAlbumPhotos {
		a.photos = a.photos[:maxAlbumPhotos]
	}
	a.deadline = time.Now().Add(albumDebounce)
}

func (a *pendingAlbum) event() Event {
	e := Event{Language: a.language, ID: a.firstID, User: a.user, Photos: &Album{FileIDs: make([]string, 0, len(a.photos))}}
	for _, photo := range a.photos {
		e.Photos.FileIDs = append(e.Photos.FileIDs, photo.fileID)
		if e.Text == "" {
			e.Text = photo.caption
		}
	}
	return e
}

// eventStream owns album state on the Run goroutine. It never schedules a
// handler itself, so updates and debounce flushes cannot invoke it concurrently.
type eventStream struct {
	ctx     context.Context
	handle  func(context.Context, Event)
	pending []*pendingAlbum
}

func (s *eventStream) emit(e Event) {
	if s.ctx.Err() == nil && s.handle != nil {
		s.handle(s.ctx, e)
	}
}

func (s *eventStream) flush(index int) {
	album := s.pending[index]
	s.pending = append(s.pending[:index], s.pending[index+1:]...)
	s.emit(album.event())
}

// expire flushes in arrival order, including after a slow handler returns.
func (s *eventStream) expire() {
	for i := 0; i < len(s.pending) && s.ctx.Err() == nil; {
		if !time.Now().Before(s.pending[i].deadline) {
			s.flush(i)
		} else {
			i++
		}
	}
}

func (s *eventStream) wait() time.Duration {
	wait := time.Hour
	for _, album := range s.pending {
		if d := time.Until(album.deadline); d < wait {
			wait = d
		}
	}
	return wait
}

func (s *eventStream) userAlbum(user int64) int {
	for i, album := range s.pending {
		if album.user == user {
			return i
		}
	}
	return -1
}

func (s *eventStream) startAlbum(e Event, group string) int {
	if len(s.pending) == maxPendingAlbums {
		s.flush(0)
	}
	s.pending = append(s.pending, &pendingAlbum{language: e.Language, user: e.User, group: group, firstID: e.ID})
	return len(s.pending) - 1
}

func (s *eventStream) accept(e Event, message *models.Message) {
	group := ""
	if e.Photos != nil {
		group = message.MediaGroupID
	}
	index := s.userAlbum(e.User)
	if index >= 0 && (group == "" || s.pending[index].group != group) {
		s.flush(index)
		index = -1
	}
	if group == "" {
		s.emit(e)
		return
	}
	if s.ctx.Err() != nil {
		return
	}
	if index < 0 {
		index = s.startAlbum(e, group)
	}
	s.pending[index].add(albumPhoto{message: message.ID, fileID: e.Photos.FileIDs[0], caption: e.Text})
}

// runEvents keeps both timer and update delivery on this goroutine. Pending
// albums are local to this invocation and are discarded when it returns.
func (b *Bot) runEvents(ctx context.Context, handle func(context.Context, Event), apiDone <-chan struct{}) {
	stream := eventStream{ctx: ctx, handle: handle}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for ctx.Err() == nil {
		stream.expire()
		if ctx.Err() != nil {
			return
		}
		timer.Reset(stream.wait())
		select {
		case <-ctx.Done():
			return
		case <-apiDone:
			return
		case <-timer.C:
		case item := <-b.incoming:
			b.processIncoming(ctx, item, &stream)
		}
	}
}

func (b *Bot) processIncoming(ctx context.Context, item incomingUpdate, stream *eventStream) {
	defer close(item.done)
	e, ok := b.updateEvent(ctx, item.update)
	if ok && ctx.Err() == nil {
		e.ID = item.update.ID
		stream.accept(e, item.update.Message)
	}
}

func (b *Bot) updateEvent(ctx context.Context, update *models.Update) (Event, bool) {
	if query := update.CallbackQuery; query != nil {
		acknowledgeCallback(ctx, b.api, query.ID)
		return callbackEvent(query)
	}
	return messageEvent(update.Message)
}
