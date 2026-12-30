package main

import (
	"context"
	"slices"

	"github.com/Intersubjective/tentura-assistant/internal/telegram"
)

const (
	maxTurns      = 8
	maxVoiceTurns = 4
	maxQueued     = 128
)

// One dispatcher owns the backlog. Skip busy users without reordering their
// messages. Reserve capacity for text and callbacks during a voice burst.
func workers(ctx context.Context, handle func(context.Context, telegram.Event)) (func(context.Context, telegram.Event), func()) {
	in := make(chan telegram.Event)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		input := in
		done := make(chan int64, maxTurns)
		active := map[int64]bool{}
		voices := 0
		var queue []telegram.Event
		for input != nil || len(active) > 0 || len(queue) > 0 {
			if ctx.Err() != nil {
				for range len(active) {
					<-done
				}
				return
			}
			blocked := map[int64]bool{}
			for i := 0; i < len(queue) && len(active) < maxTurns; {
				e := queue[i]
				_, busy := active[e.User]
				if busy || blocked[e.User] || (e.Voice != nil && voices >= maxVoiceTurns) {
					blocked[e.User] = true
					i++
					continue
				}
				queue = slices.Delete(queue, i, i+1)
				active[e.User] = e.Voice != nil
				if e.Voice != nil {
					voices++
				}
				go func() {
					handle(ctx, e)
					done <- e.User
				}()
			}
			if input == nil && len(active) == 0 {
				return
			}
			receive := input
			if len(queue) >= maxQueued {
				receive = nil
			}
			select {
			case <-ctx.Done():
			case e, ok := <-receive:
				if !ok {
					input = nil
				} else {
					queue = append(queue, e)
				}
			case user := <-done:
				if active[user] {
					voices--
				}
				delete(active, user)
			}
		}
	}()
	return func(parent context.Context, e telegram.Event) {
		select {
		case in <- e:
		case <-parent.Done():
		case <-ctx.Done():
		}
	}, func() { close(in); <-stopped }
}
