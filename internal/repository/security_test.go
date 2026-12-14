package repository

import (
	"context"
	"encoding/json"
	"github.com/afterdarksys/adpm/internal/sign"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScopedTrustAndReplay(t *testing.T) {
	dir, key, trust := signedRepo(t, time.Now().Add(time.Hour))
	server := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	index := filepath.Join(dir, "index.json")
	publish := func(body string) {
		t.Helper()
		if err := os.WriteFile(index, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := sign.Sign(index, key, "", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	publish(`{"version":2,"packages":[]}`)
	sig, _ := os.ReadFile(index + sign.SigSuffix)
	var doc struct {
		KeyID string `json:"key_id"`
	}
	json.Unmarshal(sig, &doc)
	c := Client{CacheDir: t.TempDir(), TrustDirs: trust, HTTP: server.Client(), RequireVersion: true, KeyScopes: map[string][]string{server.URL: {doc.KeyID}}}
	if _, err := c.Catalog(context.Background(), server.URL); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"version":1,"packages":[]}`, `{"version":2,"packages":[{}]}`, `{"packages":[]}`} {
		publish(body)
		if _, err := c.Catalog(context.Background(), server.URL); err == nil {
			t.Fatalf("accepted replay %s", body)
		}
	}
	c.Offline = true
	if _, err := c.Catalog(context.Background(), server.URL); err != nil {
		t.Fatalf("failed refresh destroyed cache: %v", err)
	}
	c.KeyScopes[server.URL] = []string{strings.Repeat("0", 64)}
	if _, err := c.Catalog(context.Background(), server.URL); err == nil {
		t.Fatal("accepted signer outside scope offline")
	}
	c.KeyScopes = map[string][]string{}
	if _, err := c.Catalog(context.Background(), server.URL); err == nil {
		t.Fatal("accepted unlisted repository")
	}
	c.KeyScopes = map[string][]string{server.URL: {doc.KeyID}}
	c.Offline = false
	publish(`{"version":3,"packages":[]}`)
	if _, err := c.Catalog(context.Background(), server.URL); err != nil {
		t.Fatal(err)
	}
}
