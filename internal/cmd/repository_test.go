package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/sign"
)

func TestConfiguredInstallRepositories(t *testing.T) {
	doc := map[string]interface{}{"repositories": []interface{}{
		map[string]interface{}{"name": "remote", "url": "https://packages.example.com/repo"},
		map[string]interface{}{"name": "local", "path": "/opt/repo"},
	}}
	got, err := installRepositories([]string{"@remote", "@local", "./repo"}, doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://packages.example.com/repo", "/opt/repo", "./repo"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	if _, err := installRepositories([]string{"@missing"}, doc); err == nil {
		t.Fatal("accepted missing configured repository")
	}
}

func TestSignCatalogEd25519(t *testing.T) {
	dir := t.TempDir()
	key, err := sign.Generate("catalog")
	if err != nil {
		t.Fatal(err)
	}
	private, index := filepath.Join(dir, "key.json"), filepath.Join(dir, "index.json")
	if err := sign.WritePrivate(private, key); err != nil {
		t.Fatal(err)
	}
	if err := sign.WritePublic(filepath.Join(dir, "key.pub"), key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, []byte(`{"packages":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := signCatalog(index, private, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := sign.Verify(index, "", []string{dir}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := signCatalog(index, filepath.Join(dir, "missing.json"), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("ignored missing signing key")
	}
}
