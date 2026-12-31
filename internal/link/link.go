// Package link binds an OAuth callback to the private chat that began it.
// Only the browser sees the return nonce. A restart invalidates pending links.
package link

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

type transaction struct {
	Russian        bool
	user           int64
	expires        time.Time
	verifier, code string
}

type Pending struct {
	mu    sync.Mutex
	byKey map[string]transaction
}

func random() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (p *Pending) Start(user int64, now time.Time) (state, verifier string) {
	return p.StartLocalized(user, now, false)
}
func (p *Pending) Russian(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byKey[key].Russian
}
func (p *Pending) StartLocalized(user int64, now time.Time, ru bool) (state, verifier string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byKey == nil {
		p.byKey = make(map[string]transaction)
	}
	for k, t := range p.byKey {
		if t.user == user || !now.Before(t.expires) {
			delete(p.byKey, k)
		}
	}
	if len(p.byKey) >= 4096 {
		return "", ""
	}
	state, verifier = random(), random()
	p.byKey[state] = transaction{Russian: ru, user: user, expires: now.Add(10 * time.Minute), verifier: verifier}
	return
}

func (p *Pending) Return(state, code string, now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.byKey[state]
	if !ok || t.code != "" || code == "" || len(code) > 4096 || !now.Before(t.expires) {
		return ""
	}
	delete(p.byKey, state)
	t.code = code
	n := random()
	p.byKey[n] = t
	return n
}

func (p *Pending) Take(user int64, nonce string, now time.Time) (code, verifier string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.byKey[nonce]
	if !ok || user != t.user || t.code == "" || !now.Before(t.expires) {
		return "", "", false
	}
	delete(p.byKey, nonce)
	return t.code, t.verifier, true
}

func (p *Pending) Cancel(user int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, t := range p.byKey {
		if t.user == user {
			delete(p.byKey, k)
		}
	}
}
