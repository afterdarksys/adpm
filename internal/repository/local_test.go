package repository

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalCatalogRefreshAndOffline(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "repo")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(source, "index.json")
	first := `{"packages":[{"name":"demo","version":"1"}]}`
	second := `{"packages":[{"name":"demo","version":"2"}]}`
	client := Client{CacheDir: filepath.Join(dir, "cache")}
	offline := client
	offline.Offline = true
	if _, err := offline.LocalCatalog(ctx, source); err == nil {
		t.Fatal("missing cache accepted")
	}
	for _, body := range []string{first, second} {
		if err := os.WriteFile(index, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := client.LocalCatalog(ctx, source); err != nil || string(got) != body {
			t.Fatalf("refresh: %s %v", got, err)
		}
		if got, err := offline.LocalCatalog(ctx, source); err != nil || string(got) != body {
			t.Fatalf("offline: %s %v", got, err)
		}
	}
	if err := os.WriteFile(index, []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := client.LocalCatalog(ctx, source); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	if _, err := client.LocalCatalog(ctx, source); err == nil {
		t.Fatal("silently used stale cache")
	}
	if got, err := offline.LocalCatalog(ctx, source); err != nil || string(got) != second {
		t.Fatalf("cache not preserved: %s %v", got, err)
	}
}
