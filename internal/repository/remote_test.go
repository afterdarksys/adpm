package repository

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/sign"
)

func signedRepo(t *testing.T, expiry time.Time) (string, string, []string) {
	t.Helper()
	dir, trust := t.TempDir(), t.TempDir()
	key, err := sign.Generate("repository test")
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "key.json")
	if err := sign.WritePrivate(private, key); err != nil {
		t.Fatal(err)
	}
	if err := sign.WritePublic(filepath.Join(trust, "key.pub"), key); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(dir, "index.json")
	if err := os.WriteFile(index, []byte(`{"packages":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sign.Sign(index, private, "", expiry); err != nil {
		t.Fatal(err)
	}
	return dir, private, []string{trust}
}

func TestCatalogAuthenticationAndOffline(t *testing.T) {
	dir, _, trust := signedRepo(t, time.Now().Add(time.Hour))
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.FileServer(http.Dir(dir)).ServeHTTP(w, r)
	}))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), TrustDirs: trust, HTTP: server.Client()}
	data, err := c.Catalog(context.Background(), server.URL)
	if err != nil || string(data) != `{"packages":[]}` {
		t.Fatalf("catalog: %s %v", data, err)
	}
	c.Offline = true
	before := requests.Load()
	if _, err := c.Catalog(context.Background(), server.URL+"/index.json"); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != before {
		t.Fatal("offline accessed network")
	}
	c.TrustDirs = nil
	if _, err := c.Catalog(context.Background(), server.URL); err == nil {
		t.Fatal("offline trusted revoked signer")
	}
	c.TrustDirs = trust
	files, _ := filepath.Glob(filepath.Join(c.CacheDir, "catalog-*.json"))
	if len(files) != 1 {
		t.Fatalf("cache files %v", files)
	}
	if err := os.WriteFile(files[0], []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Catalog(context.Background(), server.URL); err == nil {
		t.Fatal("accepted corrupt cache")
	}
}

func TestCatalogRejectsBadSignatures(t *testing.T) {
	for _, kind := range []string{"tampered", "untrusted", "expired", "no-expiry", "missing"} {
		t.Run(kind, func(t *testing.T) {
			expiry := time.Now().Add(time.Hour)
			if kind == "expired" {
				expiry = time.Now().Add(-time.Hour)
			}
			if kind == "no-expiry" {
				expiry = time.Time{}
			}
			dir, _, trust := signedRepo(t, expiry)
			if kind == "tampered" {
				os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"packages":[{}]}`), 0600)
			}
			if kind == "missing" {
				os.Remove(filepath.Join(dir, "index.json.adpmsig"))
			}
			if kind == "untrusted" {
				trust = nil
			}
			server := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
			defer server.Close()
			c := Client{CacheDir: t.TempDir(), TrustDirs: trust, HTTP: server.Client()}
			if _, err := c.Catalog(context.Background(), server.URL); err == nil {
				t.Fatal("accepted invalid catalog")
			}
			files, _ := os.ReadDir(c.CacheDir)
			for _, file := range files {
				// Persistent lock files carry no catalog data and must not be
				// unlinked while another process may hold the same inode.
				if strings.HasPrefix(file.Name(), ".catalog-") && strings.HasSuffix(file.Name(), ".lock") {
					continue
				}
				t.Fatalf("invalid catalog cached: %s", file.Name())
			}
		})
	}
}

func TestFailedRefreshPreservesCacheWithoutFallback(t *testing.T) {
	dir, _, trust := signedRepo(t, time.Now().Add(time.Hour))
	server := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), TrustDirs: trust, HTTP: server.Client()}
	if _, err := c.Catalog(context.Background(), server.URL); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"packages":[{}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Catalog(context.Background(), server.URL); err == nil {
		t.Fatal("silently used stale cache")
	}
	c.Offline = true
	if _, err := c.Catalog(context.Background(), server.URL); err != nil {
		t.Fatal(err)
	}
}

func TestArtifactCacheAndCorruption(t *testing.T) {
	contents := "archive bytes"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(contents)))
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); io.WriteString(w, contents) }))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), HTTP: server.Client()}
	path, err := c.Artifact(context.Background(), server.URL+"/demo.adpm", digest)
	if err != nil {
		t.Fatal(err)
	}
	c.Offline = true
	if _, err := c.Artifact(context.Background(), server.URL+"/demo.adpm", digest); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatal("cache reuse downloaded archive")
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, offline := range []bool{true, false} {
		c.Offline = offline
		if _, err := c.Artifact(context.Background(), server.URL+"/demo.adpm", digest); err == nil {
			t.Fatal("accepted corrupt cached archive")
		}
	}
}

func TestFailedDownloadsNeverPopulateCache(t *testing.T) {
	for _, kind := range []string{"truncated", "digest", "oversized", "cancelled", "offline", "not-found"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch kind {
				case "truncated":
					w.Header().Set("Content-Length", "100")
				case "oversized":
					w.Header().Set("Content-Length", fmt.Sprint(int64(maxArchive)+1))
				case "not-found":
					w.WriteHeader(http.StatusNotFound)
				}
				io.WriteString(w, "short")
			}))
			defer server.Close()
			c := Client{CacheDir: t.TempDir(), HTTP: server.Client(), Offline: kind == "offline"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "cancelled" {
				cancel()
			}
			if _, err := c.Artifact(ctx, server.URL+"/a.adpm", strings.Repeat("a", 64)); err == nil {
				t.Fatal("accepted bad download")
			}
			files, _ := os.ReadDir(c.CacheDir)
			if len(files) != 0 {
				t.Fatalf("partial download remains: %v", files)
			}
		})
	}
}

func TestURLConfinement(t *testing.T) {
	for _, raw := range []string{"http://example.com", "https://u:p@example.com", "https://example.com/?token=x", "https://example.com/#fragment", "file:///tmp/repo"} {
		if _, err := IndexURL(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, path := range []string{"../a", "a/../b", "%2e%2e/a", "//evil/a", "https://evil/a", "/a", "a?x", "a#x", "a\\b", "a//b", "./a", "a%2fb"} {
		if _, err := ArtifactURL("https://example.com/repo/index.json", path); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	got, err := ArtifactURL("https://example.com/repo/index.json", "sub/demo.adpm")
	if err != nil || got != "https://example.com/repo/sub/demo.adpm" {
		t.Fatalf("%s %v", got, err)
	}
}

func TestRedirectPolicyAndStreamingLimit(t *testing.T) {
	for _, location := range []string{"http://example.com/a", "https://elsewhere.example/a"} {
		t.Run(location, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, location, http.StatusFound) }))
			defer server.Close()
			c := Client{HTTP: server.Client()}
			if _, err := c.download(context.Background(), server.URL, 100); err == nil {
				t.Fatal("accepted redirect")
			}
		})
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		io.WriteString(w, strings.Repeat("a", 101))
	}))
	defer server.Close()
	c := Client{HTTP: server.Client()}
	if _, err := c.download(context.Background(), server.URL, 100); err == nil {
		t.Fatal("accepted unbounded streaming body")
	}
}

func TestCacheRejectsSymlinks(t *testing.T) {
	c := Client{CacheDir: t.TempDir(), Offline: true}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("bytes")))
	outside := filepath.Join(t.TempDir(), "archive")
	if err := os.WriteFile(outside, []byte("bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(c.CacheDir, digest+".adpm")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Artifact(context.Background(), "https://example.com/a", digest); err == nil {
		t.Fatal("followed cache symlink")
	}
}

func TestOfflineCatalogExpiryAndMissingCache(t *testing.T) {
	dir, _, trust := signedRepo(t, time.Now().Add(-time.Hour))
	c := Client{CacheDir: t.TempDir(), TrustDirs: trust, Offline: true}
	index := "https://example.com/repo/index.json"
	if _, err := c.Catalog(context.Background(), index); err == nil {
		t.Fatal("accepted missing offline catalog")
	}
	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(filepath.Join(dir, "index.json.adpmsig"))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(cachedCatalog{data, sig})
	if err != nil {
		t.Fatal(err)
	}
	key := sha256.Sum256([]byte(index))
	if err := os.WriteFile(filepath.Join(c.CacheDir, fmt.Sprintf("catalog-%x.json", key)), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Catalog(context.Background(), index); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired offline catalog: %v", err)
	}
}

func TestTLSCertificateVerification(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "bytes") }))
	defer server.Close()
	c := Client{}
	if _, err := c.download(context.Background(), server.URL, 100); err == nil {
		t.Fatal("accepted untrusted TLS certificate")
	}
}

func TestPackageSignatureCacheReverification(t *testing.T) {
	dir, private, trust := signedRepo(t, time.Now().Add(time.Hour))
	archive := filepath.Join(dir, "demo.adpm")
	if err := os.WriteFile(archive, []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sign.Sign(archive, private, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), TrustDirs: trust, HTTP: server.Client()}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("archive")))
	path, err := c.Artifact(context.Background(), server.URL+"/demo.adpm", digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.VerifyArtifact(context.Background(), server.URL+"/demo.adpm", path); err != nil {
		t.Fatal(err)
	}
	c.Offline = true
	if err := c.VerifyArtifact(context.Background(), server.URL+"/demo.adpm", path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+sign.SigSuffix, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.VerifyArtifact(context.Background(), server.URL+"/demo.adpm", path); err == nil {
		t.Fatal("accepted modified cached package signature")
	}
}
