package store

import (
	"bytes"
	"context"

	"errors"

	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/testdb"
)

var testKey = bytes.Repeat([]byte{0x42}, 32)

func openStore(t *testing.T, ctx context.Context, dsn string, key []byte) *Store {
	t.Helper()
	s, err := Open(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestKeyValidation(t *testing.T) {
	for _, n := range []int{0, 16, 24, 31, 33} {
		if s, err := Open(context.Background(), "invalid", make([]byte, n)); err == nil || s != nil {
			t.Fatalf("key length %d: store=%v error=%v", n, s, err)
		}
	}
}

func TestLoadSaveAndReopen(t *testing.T) {
	ctx, dsn, _ := testdb.Database(t)
	s := openStore(t, ctx, dsn, testKey)
	data, version, err := s.Load(ctx, 10)
	if err != nil || data != nil || version != 0 {
		t.Fatalf("missing: %q %d %v", data, version, err)
	}
	if err := s.Save(ctx, 10, 0, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, 10, 0, []byte("duplicate")); !errors.Is(err, ErrConflict) {
		t.Fatalf("insert conflict: %v", err)
	}
	if err := s.Save(ctx, 10, 1, []byte("second")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, 10, 1, []byte("stale")); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale conflict: %v", err)
	}
	if err := s.Save(ctx, 99, 3, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing update: %v", err)
	}
	s.Close()
	s = openStore(t, ctx, dsn, testKey)
	data, version, err = s.Load(ctx, 10)
	if err != nil || string(data) != "second" || version != 2 {
		t.Fatalf("reopen: %q %d %v", data, version, err)
	}
	if err := s.Save(ctx, -10, 0, nil); err != nil {
		t.Fatal(err)
	}
	data, version, err = s.Load(ctx, -10)
	if err != nil || len(data) != 0 || version != 1 {
		t.Fatalf("empty: %q %d %v", data, version, err)
	}
}

func TestConcurrentCAS(t *testing.T) {
	ctx, dsn, _ := testdb.Database(t)
	s := openStore(t, ctx, dsn, testKey)
	other := openStore(t, ctx, dsn, testKey)
	for _, version := range []int64{0, 1} {
		var wins atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				writer := s
				if i%2 == 0 {
					writer = other
				}
				err := writer.Save(ctx, 7, version, []byte("winner"))
				if err == nil {
					wins.Add(1)
				} else if !errors.Is(err, ErrConflict) {
					t.Errorf("save: %v", err)
				}
			}(i)
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("version %d: %d winners", version, wins.Load())
		}
	}
}

func TestEncryptionIntegrity(t *testing.T) {
	ctx, dsn, db := testdb.Database(t)
	key := append([]byte(nil), testKey...)
	s := openStore(t, ctx, dsn, key)
	key[0] ^= 0xff // Open must not retain mutable caller key material.
	secret := []byte("private user conversation that must not appear in the database")
	for _, user := range []int64{1, 2, 3, 4, 5} {
		if err := s.Save(ctx, user, 0, secret); err != nil {
			t.Fatal(err)
		}
	}
	var first, second []byte
	if err := db.QueryRow(ctx, "SELECT data FROM store_users WHERE user_id=1").Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "SELECT data FROM store_users WHERE user_id=2").Scan(&second); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(first, secret) {
		t.Fatal("plaintext stored in database")
	}
	if len(first) < 12 || bytes.Equal(first[:12], second[:12]) {
		t.Fatal("nonces are not distinct")
	}
	wrong := openStore(t, ctx, dsn, bytes.Repeat([]byte{0x11}, 32))
	if data, _, err := wrong.Load(ctx, 1); err == nil || data != nil {
		t.Fatalf("wrong key: %q %v", data, err)
	}
	mutations := []struct {
		user int64
		sql  string
	}{
		{1, "UPDATE store_users SET data=set_byte(data,15,get_byte(data,15) # 1) WHERE user_id=1"},
		{2, "UPDATE store_users SET data=(SELECT data FROM store_users WHERE user_id=3) WHERE user_id=2"},
		{3, "UPDATE store_users SET version=version+1 WHERE user_id=3"},
		{4, "UPDATE store_users SET data='\\x00'::bytea WHERE user_id=4"},
	}
	for _, m := range mutations {
		if _, err := db.Exec(ctx, m.sql); err != nil {
			t.Fatal(err)
		}
		if data, _, err := s.Load(ctx, m.user); err == nil || data != nil {
			t.Fatalf("tamper user %d: %q %v", m.user, data, err)
		}
	}
	data, version, err := s.Load(ctx, 5)
	if err != nil || !bytes.Equal(data, secret) || version != 1 {
		t.Fatalf("untampered: %q %d %v", data, version, err)
	}
}

func TestClaimConcurrentAndExpiry(t *testing.T) {
	ctx, dsn, db := testdb.Database(t)
	s := openStore(t, ctx, dsn, testKey)
	other := openStore(t, ctx, dsn, testKey)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			writer := s
			if i%2 == 0 {
				writer = other
			}
			ok, err := writer.Claim(ctx, 123)
			if err != nil {
				t.Error(err)
			} else if ok {
				wins.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("claim winners: %d", wins.Load())
	}
	if ok, err := s.Claim(ctx, 124); !ok || err != nil {
		t.Fatalf("new claim: %v %v", ok, err)
	}
	if _, err := db.Exec(ctx, "UPDATE store_updates SET claimed_at=now()-interval '8 days'"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Claim(ctx, 123); !ok || err != nil {
		t.Fatalf("expired claim: %v %v", ok, err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM store_updates WHERE update_id=124").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("expired rows were not removed")
	}
	s.Close()
	s = openStore(t, ctx, dsn, testKey)
	if ok, err := s.Claim(ctx, 123); ok || err != nil {
		t.Fatalf("reopened claim: %v %v", ok, err)
	}
}

func TestLocksAndPoolAvailability(t *testing.T) {
	ctx, dsn, _ := testdb.Database(t)
	s := openStore(t, ctx, dsn, testKey)
	other := openStore(t, ctx, dsn, testKey)
	entered := make(chan struct{})
	release := make(chan struct{})
	holder := make(chan error, 1)
	go func() { holder <- s.WithLock(ctx, 55, func() error { close(entered); <-release; return nil }) }()
	<-entered
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wait, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cancel()
			err := other.WithLock(wait, 55, func() error { t.Error("same user lock overlapped"); return nil })
			if err == nil {
				t.Error("canceled waiter succeeded")
			}
		}()
	}
	independent, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err := other.WithLock(independent, 1<<32+55, func() error {
		if err := other.Save(independent, 56, 0, []byte("free pool")); err != nil {
			return err
		}
		_, _, err := other.Load(independent, 56)
		return err
	})
	if err != nil {
		t.Errorf("other user or data pool blocked: %v", err)
	}
	wg.Wait()
	close(release)
	if err := <-holder; err != nil {
		t.Fatal(err)
	}
	if err := other.WithLock(ctx, 55, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("callback failed")
	if err := s.WithLock(ctx, 55, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("callback error: %v", err)
	}
	canceled, stop := context.WithCancel(ctx)
	if err := s.WithLock(canceled, 55, func() error { stop(); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := other.WithLock(ctx, 55, func() error { return nil }); err != nil {
		t.Fatalf("canceled holder leaked lock: %v", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("callback panic was swallowed")
			}
		}()
		_ = s.WithLock(ctx, 55, func() error { panic("callback panic") })
	}()
	if err := other.WithLock(ctx, 55, func() error { return nil }); err != nil {
		t.Fatalf("panicking holder leaked lock: %v", err)
	}
}

func TestConcurrentOpen(t *testing.T) {
	ctx, dsn, _ := testdb.Database(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(ctx, dsn, testKey)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			if _, _, err := s.Load(ctx, 1); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

func TestLockSerializesReadModifyWrite(t *testing.T) {
	ctx, dsn, _ := testdb.Database(t)
	stores := []*Store{openStore(t, ctx, dsn, testKey), openStore(t, ctx, dsn, testKey)}
	const workers = 16
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := stores[i%len(stores)]
			if err := s.WithLock(ctx, -1, func() error {
				data, version, err := s.Load(ctx, -1)
				if err != nil {
					return err
				}
				return s.Save(ctx, -1, version, append(data, 'x'))
			}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	data, version, err := stores[0].Load(ctx, -1)
	if err != nil || len(data) != workers || version != workers {
		t.Fatalf("locked updates: %q %d %v", data, version, err)
	}
}

func TestCancellationDoesNotWrite(t *testing.T) {
	ctx, dsn, _ := testdb.Database(t)
	s := openStore(t, ctx, dsn, testKey)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Save(canceled, 1, 0, []byte("canceled")); err == nil {
		t.Fatal("canceled save succeeded")
	}
	if _, _, err := s.Load(canceled, 1); err == nil {
		t.Fatal("canceled load succeeded")
	}
	if ok, err := s.Claim(canceled, 1); ok || err == nil {
		t.Fatalf("canceled claim: %v %v", ok, err)
	}
	if err := s.WithLock(canceled, 1, func() error { t.Error("canceled callback ran"); return nil }); err == nil {
		t.Fatal("canceled lock succeeded")
	}
	if data, version, err := s.Load(ctx, 1); data != nil || version != 0 || err != nil {
		t.Fatalf("canceled save changed row: %q %d %v", data, version, err)
	}
	if ok, err := s.Claim(ctx, 1); !ok || err != nil {
		t.Fatalf("canceled claim changed row: %v %v", ok, err)
	}
	for _, version := range []int64{-1, 1<<63 - 1} {
		if err := s.Save(ctx, 1, version, nil); !errors.Is(err, ErrConflict) {
			t.Fatalf("invalid version %d: %v", version, err)
		}
	}
	if err := s.WithLock(ctx, 1, nil); err == nil {
		t.Fatal("nil callback accepted")
	}
}
