package sign

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newKey(t *testing.T) (archive, privatePath, publicPath string, trust []string) {
	t.Helper()
	root := t.TempDir()
	archive = filepath.Join(root, "pkg.adpm")
	if err := os.WriteFile(archive, []byte("package-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	key, err := Generate("release")
	if err != nil {
		t.Fatal(err)
	}
	privatePath = filepath.Join(root, "release.json")
	publicPath = filepath.Join(root, "release.pub")
	if err := WritePrivate(privatePath, key); err != nil {
		t.Fatal(err)
	}
	if err := WritePublic(publicPath, key); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "trusted")
	if _, err := InstallTrusted(publicPath, dir); err != nil {
		t.Fatal(err)
	}
	return archive, privatePath, publicPath, []string{dir}
}

func TestSignAndVerify(t *testing.T) {
	archive, privatePath, _, trust := newKey(t)
	expires := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := Sign(archive, privatePath, "", expires); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(archive + ".sha256"); err != nil {
		t.Fatal(err)
	}
	result, err := Verify(archive, "", trust, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if result.Comment != "release" || result.KeyID == "" {
		t.Fatalf("result = %#v", result)
	}
	other := filepath.Join(t.TempDir(), "other.adpm")
	if err := os.WriteFile(other, []byte("different-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other+SigSuffix, mustRead(t, archive+SigSuffix), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(other, "", trust, time.Now()); err == nil || !strings.Contains(err.Error(), "FAILED") {
		t.Fatalf("signature for another archive was accepted: %v", err)
	}
}

func TestRejectsTamperedExpiredUntrustedAndMalformedSignatures(t *testing.T) {
	archive, privatePath, publicPath, trust := newKey(t)
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := Sign(archive, privatePath, "", past); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, "", trust, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired signature was accepted: %v", err)
	}

	body := mustRead(t, archive)
	body[0] ^= 0xff
	if err := os.WriteFile(archive, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, "", trust, time.Now()); err == nil || !strings.Contains(err.Error(), "FAILED") {
		t.Fatalf("tampered archive was accepted: %v", err)
	}

	fresh, freshKey, _, _ := newKey(t)
	if err := Sign(fresh, freshKey, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(fresh, "", trust, time.Now()); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("untrusted signer was accepted: %v", err)
	}

	sig := archive + SigSuffix
	if err := os.WriteFile(sig, []byte(`{"version":1,"algorithm":"rsa","hash":"sha256"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, sig, trust, time.Now()); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("rsa signature was accepted: %v", err)
	}
	oversized := filepath.Join(t.TempDir(), "big.adpmsig")
	if err := os.WriteFile(oversized, []byte(strings.Repeat("a", maxDocSize+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, oversized, trust, time.Now()); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized signature was accepted: %v", err)
	}
	if err := os.WriteFile(sig, []byte("{\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, sig, trust, time.Now()); err == nil {
		t.Fatal("truncated signature was accepted")
	}
	if err := os.WriteFile(sig, []byte(`{"version":1,"algorithm":"ed25519","hash":"sha256","key_id":"aa","public_key":"aa","sha256":"aa","signature":"aa","extra":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, sig, trust, time.Now()); err == nil {
		t.Fatal("signature with an unknown field was accepted")
	}
	link := filepath.Join(t.TempDir(), "link.adpmsig")
	if err := os.Symlink(publicPath, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, link, trust, time.Now()); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("symlink signature was accepted: %v", err)
	}
}

func TestRejectsExposedPrivateKeyAndWritableTrustStore(t *testing.T) {
	archive, privatePath, _, trust := newKey(t)
	if err := os.Chmod(privatePath, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Sign(archive, privatePath, "", time.Time{}); err == nil || !strings.Contains(err.Error(), "readable") {
		t.Fatalf("group-readable private key was used: %v", err)
	}
	if err := os.Chmod(trust[0], 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTrusted(trust); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("world-writable trust directory was used: %v", err)
	}
}

func TestRejectsNonCanonicalExpiryAndKeyIDMismatch(t *testing.T) {
	if _, err := Generate("line\nbreak"); err == nil {
		t.Fatal("multiline comment was accepted")
	}
	if _, err := Generate(strings.Repeat("x", maxComment+1)); err == nil {
		t.Fatal("oversized comment was accepted")
	}
	archive, privatePath, _, trust := newKey(t)
	expires := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := Sign(archive, privatePath, "", expires); err != nil {
		t.Fatal(err)
	}
	sigPath := archive + SigSuffix
	shifted := strings.Replace(string(mustRead(t, sigPath)), "2026-01-01T00:00:00Z", "2026-01-01T00:00:00-05:00", 1)
	if shifted == string(mustRead(t, sigPath)) {
		t.Fatal("expiry was not written into the signature")
	}
	if err := os.WriteFile(sigPath, []byte(shifted), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, "", trust, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil || !strings.Contains(err.Error(), "UTC") {
		t.Fatalf("non-canonical expiry was accepted: %v", err)
	}
	if err := Sign(archive, privatePath, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	rewritten := strings.Replace(string(mustRead(t, sigPath)), `"key_id": "`, `"key_id": "00`, 1)
	if err := os.WriteFile(sigPath, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(archive, "", trust, time.Now()); err == nil || !strings.Contains(err.Error(), "key id") {
		t.Fatalf("mismatched key id was accepted: %v", err)
	}
}

func TestDefaultTrustDirs(t *testing.T) {
	got := DefaultTrustDirs("/home/dev", "/etc/adpm/keys")
	if len(got) != 2 || got[0] != "/etc/adpm/keys" || got[1] != "/home/dev/.adpm/keys" {
		t.Fatalf("dirs = %#v", got)
	}
	system := SystemTrustDirs("")
	if len(system) != 1 || system[0] != "/etc/adpm/keys" {
		t.Fatalf("system dirs = %#v", system)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
