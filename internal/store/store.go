// Package store persists opaque, encrypted user data and Telegram update claims.
package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// ErrConflict means the supplied version no longer matches the stored version.
var ErrConflict = errors.New("store: version conflict")

//go:embed migrations/*.sql
var migrations embed.FS

// Store is safe for concurrent use. Its encryption key must remain the same
// across opens; it does not interpret the plaintext data.
type Store struct {
	pool *pgxpool.Pool
	aead cipher.AEAD
}

// Open opens a PostgreSQL store and applies embedded Goose migrations. key must
// contain exactly 32 bytes. Open copies the key; callers may reuse its buffer.
func Open(ctx context.Context, dsn string, key []byte) (*Store, error) {
	if len(key) != 32 {
		return nil, errors.New("store: AES key must contain exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("store: create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("store: create GCM: %w", err)
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("store: parse database configuration: %w", err)
	}
	if err := migrate(ctx, config.ConnConfig); err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("store: open pool: %w", err)
	}
	return &Store{pool: pool, aead: aead}, nil
}

func migrate(ctx context.Context, config *pgx.ConnConfig) error {
	// Keep migration sessions out of the application pool, including when a
	// failed migration or canceled query prevents an advisory unlock.
	db := stdlib.OpenDB(*config.Copy())
	defer db.Close()
	db.SetMaxOpenConns(1)
	migrationFS, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("store: migration filesystem: %w", err)
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 60), lock.WithUnlockTimeout(1, 1))
	if err != nil {
		return fmt.Errorf("store: migration locker: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationFS,
		goose.WithDisableGlobalRegistry(true), goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("store: migration provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// Close closes the data pool. Callers must finish outstanding operations,
// including WithLock callbacks, before closing the store.
func (s *Store) Close() { s.pool.Close() }

// Load returns nil, 0, nil for a missing user. Authentication failures never
// return plaintext; a successful load returns the version to pass to Save.
func (s *Store) Load(ctx context.Context, user int64) ([]byte, int64, error) {
	var encrypted []byte
	var version int64
	err := s.pool.QueryRow(ctx, "SELECT data, version FROM store_users WHERE user_id=$1", user).Scan(&encrypted, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("store: load: %w", err)
	}
	n := s.aead.NonceSize()
	if len(encrypted) < n+s.aead.Overhead() {
		return nil, 0, errors.New("store: invalid encrypted data")
	}
	aad := associatedData(user, version)
	data, err := s.aead.Open(nil, encrypted[:n], encrypted[n:], aad[:])
	if err != nil {
		return nil, 0, fmt.Errorf("store: authenticate data: %w", err)
	}
	return data, version, nil
}

// Save inserts version 1 when version is zero; otherwise it atomically replaces
// exactly the supplied version with version+1. A failed CAS returns ErrConflict.
func (s *Store) Save(ctx context.Context, user int64, version int64, data []byte) error {
	if version < 0 || version == math.MaxInt64 {
		return ErrConflict
	}
	next := version + 1
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("store: generate nonce: %w", err)
	}
	aad := associatedData(user, next)
	encrypted := s.aead.Seal(nonce, nonce, data, aad[:])
	query := "UPDATE store_users SET data=$3,version=version+1 WHERE user_id=$1 AND version=$2"
	if version == 0 {
		query = "INSERT INTO store_users (user_id,version,data) VALUES ($1,$2+1,$3) ON CONFLICT (user_id) DO NOTHING"
	}
	result, err := s.pool.Exec(ctx, query, user, version, encrypted)
	if err != nil {
		return fmt.Errorf("store: save: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

func associatedData(user, version int64) [16]byte {
	var aad [16]byte
	binary.BigEndian.PutUint64(aad[:8], uint64(user))
	binary.BigEndian.PutUint64(aad[8:], uint64(version))
	return aad
}

// Claim atomically claims an update ID once within the seven-day retention
// window. Each call also removes expired claims; an expired ID may be reclaimed.
func (s *Store) Claim(ctx context.Context, updateID int64) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("store: begin claim: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "DELETE FROM store_updates WHERE claimed_at < now() - interval '7 days'"); err != nil {
		return false, fmt.Errorf("store: expire claims: %w", err)
	}
	result, err := tx.Exec(ctx, "INSERT INTO store_updates (update_id) VALUES ($1) ON CONFLICT (update_id) DO NOTHING", updateID)
	if err != nil {
		return false, fmt.Errorf("store: claim: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("store: commit claim: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

// WithLock invokes fn while holding a PostgreSQL session advisory lock for user.
// A dedicated connection (not a pool slot) allows the callback and unrelated
// users to keep using even a single-connection data pool while others wait.
// Calls for the same user must not be nested. Cancellation while waiting aborts
// acquisition; cancellation after acquisition does not interrupt fn. fn must
// return before the lock can be released. Panics propagate after cleanup.
func (s *Store) WithLock(ctx context.Context, user int64, fn func() error) error {
	if fn == nil {
		return errors.New("store: lock callback must not be nil")
	}
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig.Copy())
	if err != nil {
		return fmt.Errorf("store: open lock connection: %w", err)
	}
	defer func() {
		// Closing the dedicated session releases every advisory lock, even if the
		// request was canceled or fn panicked. Never put this session in the pool.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cleanup)
	}()
	// The two-int32 key space is separate from Goose's single-int64 lock space.
	_, err = conn.Exec(ctx, "SELECT pg_advisory_lock($1::integer,$2::integer)", int32(uint64(user)>>32), int32(user))
	if err != nil {
		return fmt.Errorf("store: acquire user lock: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}
