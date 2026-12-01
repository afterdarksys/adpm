package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/afterdarksys/adpm/internal/state"
)

func archiveWith(t *testing.T, name, version, platform, binary, content string, meta map[string]any) string {
	t.Helper()
	root := t.TempDir()
	if meta == nil {
		meta = map[string]any{}
	}
	if _, ok := meta["name"]; !ok {
		meta["name"] = name
	}
	if _, ok := meta["version"]; !ok {
		meta["version"] = version
	}
	if _, ok := meta["platforms"]; !ok {
		meta["platforms"] = []string{platform}
	}
	encoded, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "META.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "INSTALL.sh"), []byte("#!/bin/bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if binary != "" {
		dir := filepath.Join(root, "bin", platform)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, binary), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(t.TempDir(), name+"-"+version+".adpm")
	if err := pkgarchive.WriteCPIO(root, archive, "gzip"); err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestInstallUpgradeRollbackAndUninstall(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	first := archiveWith(t, "lifecycle", "1.0.0", platform, "echo", "one", nil)
	if err := opts.Install(first); err != nil {
		t.Fatal(err)
	}
	echo := filepath.Join(opts.Prefix, "bin", "echo")
	if _, err := os.Stat(echo); err != nil {
		t.Fatal(err)
	}
	owners, err := state.ReadOwners(opts.DB)
	if err != nil {
		t.Fatal(err)
	}
	claimed := owners["files"].(map[string]any)[echo].(map[string]any)
	if claimed["package"] != "lifecycle" {
		t.Fatalf("owner = %v", claimed)
	}
	second := archiveWith(t, "lifecycle", "2.0.0", platform, "cat", "two", nil)
	if err := opts.Upgrade(second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(echo); !os.IsNotExist(err) {
		t.Fatalf("old file remains: %v", err)
	}
	cat := filepath.Join(opts.Prefix, "bin", "cat")
	if _, err := os.Stat(cat); err != nil {
		t.Fatal(err)
	}
	if err := opts.Rollback("lifecycle"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(echo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cat); !os.IsNotExist(err) {
		t.Fatalf("upgraded file remains after rollback: %v", err)
	}
	if err := opts.Uninstall("lifecycle"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(echo); !os.IsNotExist(err) {
		t.Fatalf("uninstall left %s: %v", echo, err)
	}
}

func TestDependencyAndPlatformRejection(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	missing := archiveWith(t, "needs-base", "1.0.0", platform, "", "", map[string]any{
		"dependencies": map[string]any{"missing-package": map[string]any{"type": "adpm", "version": ">=1.0"}},
	})
	if err := opts.Install(missing); err == nil || !strings.Contains(err.Error(), "missing-package") {
		t.Fatalf("expected missing dependency, got %v", err)
	}
	foreign := "linux-x86_64"
	if platform == foreign {
		foreign = "darwin-arm64"
	}
	bad := archiveWith(t, "foreign", "1.0.0", foreign, "echo", "x", map[string]any{"platforms": []string{foreign}})
	if err := opts.Install(bad); err == nil || !strings.Contains(err.Error(), foreign) {
		t.Fatalf("expected platform rejection, got %v", err)
	}
}

func TestChecksumAndRequiredSignature(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir(), Verify: true}
	archive := archiveWith(t, "verified", "1.0.0", platform, "date", "now", nil)
	sum, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(sum)
	sidecar := hex.EncodeToString(digest[:]) + "  " + filepath.Base(archive) + "\n"
	if err := os.WriteFile(archive+".sha256", []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := opts.Install(archive); err != nil {
		t.Fatal(err)
	}
	tampered := filepath.Join(t.TempDir(), "tampered.adpm")
	body, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tampered, append(body, 'x'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tampered+".sha256", []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.Prefix = t.TempDir()
	if err := opts.Install(tampered); err == nil || !strings.Contains(err.Error(), "FAILED") {
		t.Fatalf("tampered checksum was accepted: %v", err)
	}
	opts.VerifyRequired = true
	if err := opts.Install(archive); err == nil || !strings.Contains(err.Error(), "REQUIRED") {
		t.Fatalf("missing signature was accepted: %v", err)
	}
}

func TestEd25519SignatureRequired(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	archive := archiveWith(t, "signedpkg", "1.0.0", platform, "date", "now", nil)
	key, err := sign.Generate("publisher")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	privatePath := filepath.Join(root, "release.json")
	publicPath := filepath.Join(root, "release.pub")
	if err := sign.WritePrivate(privatePath, key); err != nil {
		t.Fatal(err)
	}
	if err := sign.WritePublic(publicPath, key); err != nil {
		t.Fatal(err)
	}
	if err := sign.Sign(archive, privatePath, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	trust := t.TempDir()
	if _, err := sign.InstallTrusted(publicPath, trust); err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir(), VerifyRequired: true, TrustDirs: []string{trust}}
	if err := opts.Install(archive); err != nil {
		t.Fatal(err)
	}

	tampered := filepath.Join(t.TempDir(), "tampered.adpm")
	body, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	body[len(body)-1] ^= 0xff
	if err := os.WriteFile(tampered, body, 0o644); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	sidecar := hex.EncodeToString(digest[:]) + "  " + filepath.Base(tampered) + "\n"
	if err := os.WriteFile(tampered+".sha256", []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(archive + sign.SigSuffix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tampered+sign.SigSuffix, sig, 0o644); err != nil {
		t.Fatal(err)
	}
	opts.DB = t.TempDir()
	opts.Prefix = t.TempDir()
	if err := opts.Install(tampered); err == nil || !strings.Contains(err.Error(), "FAILED") {
		t.Fatalf("tampered signed archive was accepted: %v", err)
	}
	opts.TrustDirs = []string{t.TempDir()}
	opts.Prefix = t.TempDir()
	if err := opts.Install(archive); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("untrusted signature was accepted: %v", err)
	}
}

func TestOwnershipConflictAndBadIdentity(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	first := archiveWith(t, "owner-a", "1.0.0", platform, "cp", "a", nil)
	second := archiveWith(t, "owner-b", "1.0.0", platform, "cp", "b", nil)
	if err := opts.Install(first); err != nil {
		t.Fatal(err)
	}
	if err := opts.Install(second); err == nil || !strings.Contains(err.Error(), "owner-a") {
		t.Fatalf("expected ownership conflict, got %v", err)
	}
	bad := archiveWith(t, "ok", "1.0.0", platform, "", "", map[string]any{"name": "../escape"})
	if err := opts.Install(bad); err == nil {
		t.Fatal("path-like package name was accepted")
	}
}

func TestPayloadSymlinkEscapeIsRejected(t *testing.T) {
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	meta := map[string]any{"name": "linked", "version": "1.0.0", "platforms": []string{platform}}
	encoded, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "META.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "INSTALL.sh"), []byte("#!/bin/bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(root, "payload", platform)
	if err := os.MkdirAll(payload, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside", filepath.Join(payload, "escape")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "linked.adpm")
	if err := pkgarchive.WriteCPIO(root, archive, "gzip"); err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	if err := opts.Install(archive); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink escape, got %v", err)
	}
}

func TestSystemInstallRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("already root")
	}
	err := (Options{System: true}).Install("unused.adpm")
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("expected root requirement, got %v", err)
	}
}
