// Package token manages the credentials that allow clients to open tunnels.
//
// Tokens are 256 random bits, so a plain SHA-256 is enough to store them
// safely: a slow password hash protects guessable secrets, and these are not.
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// prefix makes leaked tokens recognisable to people and secret scanners.
const prefix = "burrow_"

// Limits on how long a guest token may live.
const (
	MinGuestTTL = time.Minute
	MaxGuestTTL = 24 * time.Hour
)

// ErrExpired reports a genuine token whose time is over.
var ErrExpired = errors.New("token has expired")

// Record is what the server keeps about a token. The token itself is not
// recoverable from it.
type Record struct {
	ID      string    `json:"id"`
	Name    string    `json:"name,omitempty"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
	// Guest marks a token that lends the server to someone else for a while.
	Guest bool `json:"guest,omitempty"`
	// Expires is zero for tokens that last until they are revoked.
	Expires time.Time `json:"expires,omitzero"`
}

// Expired reports whether the token's time is over.
func (r Record) Expired() bool {
	return !r.Expires.IsZero() && !time.Now().Before(r.Expires)
}

// Store keeps one file per token in a directory. That makes creating and
// revoking atomic without locking, even while a server is running.
type Store struct{ dir string }

func NewStore(dir string) *Store { return &Store{dir: dir} }

// Create makes an owner token, which does not expire. Only its hash is stored,
// so the token cannot be retrieved again.
func (s *Store) Create(name string) (string, Record, error) {
	return s.create(Record{Name: name})
}

// CreateGuest makes a guest token that expires after ttl.
func (s *Store) CreateGuest(ttl time.Duration) (string, Record, error) {
	if ttl < MinGuestTTL || ttl > MaxGuestTTL {
		return "", Record{}, fmt.Errorf("a guest token must last between %v and %v", MinGuestTTL, MaxGuestTTL)
	}
	return s.create(Record{Name: "guest", Guest: true, Expires: time.Now().UTC().Add(ttl).Truncate(time.Second)})
}

func (s *Store) create(rec Record) (string, Record, error) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // Documented never to fail.
	tok := prefix + base64.RawURLEncoding.EncodeToString(secret)

	id := make([]byte, 4)
	_, _ = rand.Read(id)
	sum := sha256.Sum256([]byte(tok))
	rec.ID = hex.EncodeToString(id)
	rec.SHA256 = hex.EncodeToString(sum[:])
	rec.Created = time.Now().UTC().Truncate(time.Second)
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", Record{}, err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return "", Record{}, err
	}
	// Write then rename, so a running server never reads half a file.
	tmp := filepath.Join(s.dir, rec.ID+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return "", Record{}, err
	}
	if err := os.Rename(tmp, s.path(rec.ID)); err != nil {
		_ = os.Remove(tmp)
		return "", Record{}, err
	}
	return tok, rec, nil
}

// List returns all records, oldest first.
func (s *Store) List() ([]Record, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []Record
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue // Revoked since ReadDir.
		}
		if err != nil {
			return nil, err
		}
		var rec Record
		if err := json.Unmarshal(data, &rec); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		recs = append(recs, rec)
	}
	slices.SortFunc(recs, func(a, b Record) int { return a.Created.Compare(b.Created) })
	return recs, nil
}

var validID = regexp.MustCompile(`^[0-9a-f]{8}$`)

// Revoke deletes a token by ID.
func (s *Store) Revoke(id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("invalid token ID %q", id)
	}
	err := os.Remove(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no token with ID %q", id)
	}
	return err
}

// Authenticate returns the record of the matching token, or ErrExpired if there
// is one but its time is over. It reads the directory every time, so new and
// revoked tokens take effect without a restart.
func (s *Store) Authenticate(tok string) (match Record, ok bool, err error) {
	recs, err := s.List()
	if err != nil || !strings.HasPrefix(tok, prefix) {
		return Record{}, false, err
	}
	sum := sha256.Sum256([]byte(tok))
	// No early exit, so timing does not reveal which record matched.
	for _, rec := range recs {
		want, err := hex.DecodeString(rec.SHA256)
		if err == nil && subtle.ConstantTimeCompare(sum[:], want) == 1 {
			match, ok = rec, true
		}
	}
	if ok && match.Expired() {
		return Record{}, false, ErrExpired
	}
	return match, ok, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }
