// Package accesskeys manages named API credentials in an atomically updated file.
package accesskeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/gofrs/flock"
)

const Filename = "access-keys.json"
const DefaultRequestsPerMinute = 30

type Store string

type Key struct {
	Name              string    `json:"name"`
	CreatedAt         time.Time `json:"created_at"`
	Legacy            bool      `json:"legacy,omitempty"`
	RequestsPerMinute int       `json:"requests_per_minute"`
}

type record struct {
	Key
	Digest [sha256.Size]byte `json:"sha256"`
}

var keyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func (store Store) read() (map[string]record, error) {
	data, err := os.ReadFile(string(store))
	if err != nil {
		return nil, err
	}
	var records map[string]record
	if err := json.Unmarshal(data, &records); err != nil || records == nil {
		return nil, errors.New("invalid API key store")
	}
	for name, entry := range records {
		if !keyName.MatchString(name) || entry.Name != name || entry.RequestsPerMinute < 0 {
			return nil, errors.New("invalid API key record")
		}
		// Stores created before per-key limits did not include this field.
		if entry.RequestsPerMinute == 0 {
			entry.RequestsPerMinute = DefaultRequestsPerMinute
			records[name] = entry
		}
	}
	return records, nil
}

func (store Store) List() ([]Key, error) {
	records, err := store.read()
	if err != nil {
		return nil, err
	}
	keys := make([]Key, 0, len(records))
	for _, entry := range records {
		keys = append(keys, entry.Key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Name < keys[j].Name })
	return keys, nil
}

// Accepts checks the current file, so replacements apply to the next request.
func (store Store) Accepts(authorization, azureKey string) bool {
	_, ok := store.Authenticate(authorization, azureKey)
	return ok
}

// Authenticate returns only the metadata of the matching key, never its digest.
// Scan every record even after a match. Authorization takes precedence if both
// headers contain different valid credentials.
func (store Store) Authenticate(authorization, azureKey string) (Key, bool) {
	if authorization == "" && azureKey == "" {
		return Key{}, false
	}
	records, err := store.read()
	if err != nil {
		return Key{}, false
	}
	const bearer = "Bearer "
	if len(authorization) > len(bearer) && authorization[:len(bearer)] == bearer {
		authorization = authorization[len(bearer):]
	}
	first := sha256.Sum256([]byte(authorization))
	second := sha256.Sum256([]byte(azureKey))
	var authMatch, azureMatch Key
	for _, entry := range records {
		if subtle.ConstantTimeCompare(first[:], entry.Digest[:]) == 1 && authorization != "" {
			authMatch = entry.Key
		}
		if subtle.ConstantTimeCompare(second[:], entry.Digest[:]) == 1 && azureKey != "" {
			azureMatch = entry.Key
		}
	}
	if authMatch.Name != "" {
		return authMatch, true
	}
	return azureMatch, azureMatch.Name != ""
}

// Seed imports the original Docker key exactly once. An empty existing store
// still counts as initialized, so a revoked key is never imported again.
func (store Store) Seed(ctx context.Context, token string) error {
	if token == "" {
		return errors.New("missing initial API key")
	}
	return store.update(ctx, func(records map[string]record, initialized bool) (bool, error) {
		if initialized {
			return false, nil
		}
		records["default"] = record{
			Key:    Key{Name: "default", CreatedAt: time.Now().UTC(), Legacy: true, RequestsPerMinute: DefaultRequestsPerMinute},
			Digest: sha256.Sum256([]byte(token)),
		}
		return true, nil
	})
}

// Issue creates or replaces a named credential and returns its secret once.
func (store Store) Issue(ctx context.Context, name string, replace bool) (string, error) {
	if !keyName.MatchString(name) {
		return "", errors.New("use 1–64 letters, numbers, hyphens or underscores, starting with a letter or number")
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	token := "flr_" + hex.EncodeToString(secret[:])
	err := store.update(ctx, func(records map[string]record, _ bool) (bool, error) {
		old, exists := records[name]
		if replace && !exists {
			return false, fmt.Errorf("API key %q does not exist", name)
		}
		if !replace && exists {
			return false, fmt.Errorf("API key %q already exists", name)
		}
		limit := DefaultRequestsPerMinute
		if exists {
			limit = old.RequestsPerMinute
		}
		records[name] = record{
			Key:    Key{Name: name, CreatedAt: time.Now().UTC(), RequestsPerMinute: limit},
			Digest: sha256.Sum256([]byte(token)),
		}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// SetLimit updates the named credential without replacing the secret.
func (store Store) SetLimit(ctx context.Context, name string, requestsPerMinute int) error {
	if requestsPerMinute <= 0 {
		return errors.New("requests per minute must be a positive integer")
	}
	return store.update(ctx, func(records map[string]record, _ bool) (bool, error) {
		entry, exists := records[name]
		if !exists {
			return false, fmt.Errorf("API key %q does not exist", name)
		}
		entry.RequestsPerMinute = requestsPerMinute
		records[name] = entry
		return true, nil
	})
}

func (store Store) Revoke(ctx context.Context, name string) error {
	return store.update(ctx, func(records map[string]record, _ bool) (bool, error) {
		if _, exists := records[name]; !exists {
			return false, fmt.Errorf("API key %q does not exist", name)
		}
		delete(records, name)
		return true, nil
	})
}

func (store Store) update(ctx context.Context, edit func(map[string]record, bool) (bool, error)) error {
	path := string(store)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	lock := flock.New(path+".lock", flock.SetPermissions(0600))
	locked, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("could not lock API key store")
	}
	defer lock.Close()

	records, err := store.read()
	initialized := err == nil
	if errors.Is(err, os.ErrNotExist) {
		records = make(map[string]record)
	} else if err != nil {
		return err
	}
	changed, err := edit(records, initialized)
	if err != nil || !changed {
		return err
	}
	file, err := os.CreateTemp(dir, ".access-keys-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(records)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
