package accesskeys

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestNamedKeysRotateAndRevoke(t *testing.T) {
	ctx := context.Background()
	store := Store(filepath.Join(t.TempDir(), Filename))
	legacy := "legacy-secret"
	if err := store.Seed(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	old, err := store.Issue(ctx, "cursor", false)
	if err != nil {
		t.Fatal(err)
	}
	mobile, err := store.Issue(ctx, "mobile", false)
	if err != nil {
		t.Fatal(err)
	}
	if !store.Accepts("Bearer "+old, "") || !store.Accepts("", mobile) || !store.Accepts(legacy, "") {
		t.Fatal("all active keys should work")
	}
	if err := store.SetLimit(ctx, "cursor", 7); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLimit(ctx, "cursor", 0); err == nil {
		t.Fatal("expected a positive limit")
	}
	if key, ok := store.Authenticate("Bearer "+old, mobile); !ok || key.Name != "cursor" || key.RequestsPerMinute != 7 {
		t.Fatal("authentication should return the matching key's metadata")
	}
	renewed, err := store.Issue(ctx, "cursor", true)
	if err != nil {
		t.Fatal(err)
	}
	if renewed == old || store.Accepts("Bearer "+old, "") || !store.Accepts("Bearer "+renewed, "") || !store.Accepts("", mobile) {
		t.Fatal("rotation should invalidate only the old value")
	}
	if key, ok := store.Authenticate("", renewed); !ok || key.RequestsPerMinute != 7 {
		t.Fatal("rotating must preserve the configured limit")
	}
	if err := store.Revoke(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err := store.Seed(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if store.Accepts(legacy, "") || store.Accepts("", "") {
		t.Fatal("a revoked or empty credential must remain invalid")
	}
	info, err := os.Stat(string(store))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatalf("expected a private key store: %v", err)
	}
	data, err := os.ReadFile(string(store))
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{old, renewed, mobile, legacy} {
		if strings.Contains(string(data), token) {
			t.Fatal("found a plaintext key in the store")
		}
	}
}

func TestExistingKeyWithoutLimit(t *testing.T) {
	store := Store(filepath.Join(t.TempDir(), Filename))
	ctx := context.Background()
	if err := store.Seed(ctx, "existing"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(string(store))
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	delete(records["default"], "requests_per_minute")
	data, err = json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(string(store), data, 0600); err != nil {
		t.Fatal(err)
	}
	key, ok := store.Authenticate("Bearer existing", "")
	if !ok || key.RequestsPerMinute != DefaultRequestsPerMinute {
		t.Fatal("existing keys should retain access with the default limit")
	}
}

func TestConcurrentCreatesDoNotLoseUpdates(t *testing.T) {
	store := Store(filepath.Join(t.TempDir(), Filename))
	names := []string{"cursor", "desktop", "mobile", "agent", "laptop", "tablet"}
	var group sync.WaitGroup
	for _, name := range names {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := store.Issue(context.Background(), name, false); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	keys, err := store.List()
	if err != nil || len(keys) != len(names) {
		t.Fatalf("concurrent updates did not preserve every key: %v", err)
	}
}
