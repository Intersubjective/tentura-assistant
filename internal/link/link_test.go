package link

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBrowserNeedsOriginalTelegramUser(t *testing.T) {
	var p Pending
	now := time.Now()
	state, verifier := p.Start(17, now)
	if len(verifier) < 43 || verifier == state {
		t.Fatal("weak PKCE separation")
	}
	if _, _, ok := p.Take(17, state, now); ok {
		t.Fatal("authorization state alone worked")
	}
	nonce := p.Return(state, "secret", now)
	if nonce == "" || nonce == state || len(nonce) > 64 {
		t.Fatal("invalid deep link")
	}
	if p.Return(state, "second", now) != "" {
		t.Fatal("replayed callback")
	}
	if _, _, ok := p.Take(18, nonce, now); ok {
		t.Fatal("forwarded link worked")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			code, v, ok := p.Take(17, nonce, now)
			if ok {
				if code != "secret" || v != verifier {
					t.Error("wrong credentials")
				}
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("expected exactly one exchange")
	}
}
func TestExpiryCancellationAndReplacement(t *testing.T) {
	var p Pending
	now := time.Now()
	state, _ := p.Start(1, now)
	if p.Return(state, "x", now.Add(11*time.Minute)) != "" {
		t.Fatal("expired state accepted")
	}
	for _, op := range []string{"cancel", "replace", "timeout"} {
		state, _ = p.Start(1, now)
		n := p.Return(state, "x", now)
		switch op {
		case "cancel":
			p.Cancel(1)
		case "replace":
			p.Start(1, now)
		case "timeout":
			now = now.Add(11 * time.Minute)
		}
		if _, _, ok := p.Take(1, n, now); ok {
			t.Fatal(op)
		}
	}
}

func TestParallelLoginsAndCallbackLimits(t *testing.T) {
	var p Pending
	now := time.Now()
	state, _ := p.Start(1, now)
	p.Start(2, now)
	for _, bad := range []string{"", strings.Repeat("x", 4097)} {
		if p.Return(state, bad, now) != "" {
			t.Fatal("invalid code accepted")
		}
	}
	n := p.Return(state, strings.Repeat("x", 4096), now)
	if n == "" || p.Return(n, "swap", now) != "" {
		t.Fatal("nonce and state interchangeable or login lost")
	}
	if _, _, ok := p.Take(1, n, now); !ok {
		t.Fatal("another user invalidated transaction")
	}
}

func TestPendingCapacityRecoversOnExpiry(t *testing.T) {
	var p Pending
	now := time.Now()
	for u := int64(1); u <= 4096; u++ {
		if s, _ := p.Start(u, now); s == "" {
			t.Fatal(u)
		}
	}
	if s, _ := p.Start(4097, now); s != "" {
		t.Fatal("unbounded pending logins")
	}
	if s, _ := p.Start(4097, now.Add(10*time.Minute)); s == "" {
		t.Fatal("no capacity after expiry")
	}
}
