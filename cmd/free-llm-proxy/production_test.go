package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestProductionKeySurvivesConcurrentStarts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	target := productionTarget{}
	if _, err := target.readKey(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing key should not exist: %v", err)
	}
	var group sync.WaitGroup
	keys := make([]string, 8)
	for i := range keys {
		group.Add(1)
		go func() {
			defer group.Done()
			key, err := target.ensureKey()
			if err != nil {
				t.Error(err)
			}
			keys[i] = key
		}()
	}
	group.Wait()
	for _, key := range keys {
		if len(key) != 68 || key != keys[0] {
			t.Fatal("concurrent starts must share one generated private key")
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target.keyPath())
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("expected a private key file: %v", err)
		}
	}
}

func TestCheckProductionURL(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	ctx := context.Background()
	address, err := checkProductionURL(ctx, server.URL+"/v1/", "test-key", server.Client())
	if err != nil || address != server.URL+"/v1" {
		t.Fatalf("expected an authenticated endpoint, got %q (%v)", address, err)
	}
	if _, err := checkProductionURL(ctx, server.URL, "wrong-key", server.Client()); err == nil {
		t.Fatal("accepted the wrong key")
	}
	for _, candidate := range []string{"http://example.com", "https://u:p@example.com", server.URL + "/health", server.URL + "/v1?key=secret"} {
		if _, err := checkProductionURL(ctx, candidate, "test-key", server.Client()); err == nil {
			t.Fatal("accepted an insecure or invalid production address")
		}
	}
}

func TestProductionProbeDoesNotSendKeyToUnprotectedEndpoint(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unprotected endpoint received the private key")
		}
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	_, err := checkProductionURL(context.Background(), server.URL, "test-key", server.Client())
	if err == nil || !strings.Contains(err.Error(), "reject anonymous connections") {
		t.Fatalf("expected an authentication requirement, got %v", err)
	}
}

func TestProductionProbeDoesNotFollowRedirects(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			t.Error("the probe followed a redirect")
		}
		if r.Header.Get("Authorization") == "" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/redirect", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client := productionHTTPClient()
	client.Transport = server.Client().Transport
	if _, err := checkProductionURL(context.Background(), server.URL, "test-key", client); err == nil {
		t.Fatal("accepted a redirected response")
	}
}

func TestProductionContextsUseSeparateKeyFiles(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	local := productionTarget{}
	remote := productionTarget{context: "fixture"}
	if local.keyPath() == remote.keyPath() {
		t.Fatal("the remote context reused the local key path")
	}
}
