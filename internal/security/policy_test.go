package security

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPolicyValidation(t *testing.T) {
	for _, doc := range []string{`{}`, `null`, `{"version":2}`, `{"version":1,"require_scan":true}`, `{"version":1,"require_scna":true}`, `{"version":1} {}`, `{"version":1,"repositories":{"https://example.test":[]}}`} {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Fatalf("accepted %s", doc)
		}
	}
	if _, err := Parse([]byte(`{"version":1,"deny_hooks":true,"require_scan":true,"scanner":"/usr/local/bin/trivy"}`)); err != nil {
		t.Fatal(err)
	}
}
func TestUntrustedPolicyPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "policy")
	if err := os.WriteFile(p, []byte(`{}`), 0666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0666); err != nil {
		t.Fatal(err)
	}
	if err := RootOwned(p); err == nil {
		t.Fatal("accepted writable policy")
	}
}
