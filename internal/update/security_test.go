package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/config"
	"github.com/afterdarksys/adpm/internal/repository"
	"github.com/afterdarksys/adpm/internal/sign"
)

func TestAuthenticatedUpdateRejectsUnsignedAndReplay(t *testing.T) {
	dir, trust := t.TempDir(), t.TempDir()
	key, err := sign.Generate("update test")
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
	if err := os.WriteFile(index, []byte(`{"version":2,"packages":[{"name":"demo","version":"2.0"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	repos := []config.Repository{{Name: "test", URL: server.URL}}
	client := repository.Client{CacheDir: t.TempDir(), TrustDirs: []string{trust}, HTTP: server.Client()}
	if reports, err := CheckAuthenticated(context.Background(), repos, nil, client, false); err == nil || len(reports) != 0 {
		t.Fatalf("unsigned catalog accepted: %v %v", reports, err)
	}
	if err := sign.Sign(index, private, "", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	reports, err := CheckAuthenticated(context.Background(), repos, map[string]string{"demo": "1.0"}, client, false)
	if err != nil || len(reports) != 1 || reports[0].Status != "update available" {
		t.Fatalf("%v %v", reports, err)
	}
	if err := os.WriteFile(index, []byte(`{"version":1,"packages":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sign.Sign(index, private, "", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckAuthenticated(context.Background(), repos, nil, client, false); err == nil {
		t.Fatal("replay accepted")
	}
	if _, err := CheckAuthenticated(context.Background(), []config.Repository{{Name: "local", Path: dir}}, nil, client, true); err == nil {
		t.Fatal("local policy bypass")
	}
}
