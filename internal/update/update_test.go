package update

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/config"
)

func TestCheckLocalCatalog(t *testing.T) {
	dir := t.TempDir()
	sum := strings.Repeat("ab", 32)
	index := `{"packages":[{"name":"demo","version":"1.10.0","sha256":"` + sum + `"},{"name":"demo","version":"1.2.0","sha256":"` + sum + `"},{"name":"other","version":"1.0.0"}]}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	reports, err := Check(context.Background(), []config.Repository{{Name: "local", Path: dir}}, map[string]string{"demo": "1.2.0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 3 {
		t.Fatalf("reports = %#v", reports)
	}
	if reports[0].Status != "update available" || reports[1].Status != "current" || reports[2].Status != "not installed" {
		t.Fatalf("statuses = %s, %s, %s", reports[0].Status, reports[1].Status, reports[2].Status)
	}
	if _, err := Check(context.Background(), []config.Repository{{Name: "bad", URL: "http://packages.example/adpm"}}, nil, nil); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http repository was accepted: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"packages":[{"name":"../escape","version":"1"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), []config.Repository{{Name: "local", Path: dir}}, nil, nil); err == nil {
		t.Fatal("path-like package name was accepted")
	}
}

func TestHTTPSCatalogAndInsecureRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"packages":[{"name":"demo","version":"2.0.0"}]}`))
	}))
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	reports, err := Check(context.Background(), []config.Repository{{Name: "up", URL: server.URL}}, nil, NewClient(pool))
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports[0].Version != "2.0.0" || reports[0].Status != "not installed" {
		t.Fatalf("reports = %#v", reports)
	}

	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/index.json", http.StatusFound)
	}))
	defer redirect.Close()
	pool = x509.NewCertPool()
	pool.AddCert(redirect.Certificate())
	if _, err := Check(context.Background(), []config.Repository{{Name: "redir", URL: redirect.URL}}, nil, NewClient(pool)); err == nil || !strings.Contains(err.Error(), "non-https") {
		t.Fatalf("http redirect was followed: %v", err)
	}
}

func TestClientRequiresTLS13(t *testing.T) {
	client := NewClient(nil)
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.TLSClientConfig.MinVersion != tls.VersionTLS13 || transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("tls config = %#v", transport.TLSClientConfig)
	}
}

func TestOversizedIndexIsRejected(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(strings.Repeat("x", maxIndexSize+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), []config.Repository{{Name: "local", Path: dir}}, nil, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized index was accepted: %v", err)
	}
}
