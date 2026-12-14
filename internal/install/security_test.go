package install

import (
	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/security"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyBlocksBeforeHookOrPayload(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	archive := archiveWith(t, "blocked", "1.0", platform, "blocked", "payload", nil)
	root := t.TempDir()
	if err := pkgarchive.ExtractAuto(archive, root); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "executed")
	os.WriteFile(filepath.Join(root, "INSTALL.sh"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700)
	o := Options{DB: t.TempDir(), Prefix: t.TempDir(), policy: security.Policy{Version: 1, DenyHooks: true}}
	err = o.installTree(o.DB, o.Prefix, root, archive, "install")
	if err == nil || !strings.Contains(err.Error(), "denies hook") {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("hook ran")
	}
	if _, err := os.Stat(filepath.Join(o.Prefix, "bin", "blocked")); !os.IsNotExist(err) {
		t.Fatal("payload installed")
	}
}
func TestPolicyRejectsPipAndUntrustedScanner(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "python"), 0700)
	os.WriteFile(filepath.Join(root, "python", "demo.whl"), nil, 0600)
	o := Options{policy: security.Policy{RequireScan: true, Scanner: "/nonexistent/scanner"}}
	if err := o.checkSecurityTree(root); err == nil || !strings.Contains(err.Error(), "pip") {
		t.Fatal(err)
	}
	if err := o.checkSecurityTree(t.TempDir()); err == nil {
		t.Fatal("accepted missing scanner")
	}
}
