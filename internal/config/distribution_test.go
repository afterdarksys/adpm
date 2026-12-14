package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, root, path, contents string) {
	t.Helper()
	p := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDistributionFamiliesAndProvenance(t *testing.T) {
	for _, tc := range []struct{ id, like, family, backend, source string }{
		{"rocky", "rhel fedora", "redhat", "dnf/yum", "etc/yum.repos.d/base.repo"},
		{"ubuntu", "debian", "debian", "apt", "etc/apt/sources.list.d/base.sources"},
		{"custom", "debian", "debian", "apt", "etc/apt/sources.list"},
		{"arch", "", "arch", "pacman", "etc/pacman.conf"},
		{"alpine", "", "alpine", "apk", "etc/apk/repositories"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			root := t.TempDir()
			fixture(t, root, "etc/os-release", "ID="+tc.id+"\nID_LIKE=\""+tc.like+"\"\nVERSION_ID='1.2'\n")
			fixture(t, root, tc.source, "https://user:secret@example.invalid/repo")
			d, err := DetectDistribution(root, "linux")
			if err != nil {
				t.Fatal(err)
			}
			if d.Family != tc.family || d.Backend != tc.backend || d.Version != "1.2" || len(d.Sources) != 2 {
				t.Fatalf("%+v", d)
			}
			if len(d.Sources[1].SHA256) != 64 || d.Sources[1].Path != "/"+tc.source {
				t.Fatalf("%+v", d.Sources)
			}
			before := d.Sources[1].SHA256
			fixture(t, root, tc.source, "changed")
			d, err = DetectDistribution(root, "linux")
			if err != nil || d.Sources[1].SHA256 == before {
				t.Fatalf("source hash not updated: %v", err)
			}
		})
	}
}

func TestDistributionFallbackAndMalformed(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "usr/lib/os-release", "ID=unknown\n")
	d, err := DetectDistribution(root, "linux")
	if err != nil || d.Family != "unknown" || d.Sources[0].Path != "/usr/lib/os-release" {
		t.Fatalf("%+v %v", d, err)
	}
	fixture(t, root, "etc/os-release", "ID=\"unterminated\n")
	if _, err := DetectDistribution(root, "linux"); err == nil {
		t.Fatal("accepted malformed preferred os-release")
	}
	d, err = DetectDistribution(t.TempDir(), "darwin")
	if err != nil || d.Family != "macos" {
		t.Fatalf("%+v %v", d, err)
	}
	fields, err := parseOSRelease([]byte("ID='$(touch /tmp/never-execute)'\n"))
	if err != nil || !strings.Contains(fields["ID"], "$(") {
		t.Fatalf("%v %v", fields, err)
	}
}

func TestVerifySettings(t *testing.T) {
	for _, doc := range []map[string]interface{}{
		{"database": "relative"},
		{"prefix": 42},
		{"logging": map[string]interface{}{"file": "/var/log/adpm/a.log", "level": "nonsense"}},
		{"logging": map[string]interface{}{"enabled": true}},
		{"defaults": []interface{}{}},
		{"repositories": []interface{}{map[string]interface{}{"name": "bad", "url": "https://example.com/?secret=1"}}},
	} {
		if err := Verify(doc); err == nil {
			t.Fatalf("accepted %+v", doc)
		}
	}
	if err := Verify(map[string]interface{}{"database": "~/.local/share/adpm", "logging": map[string]interface{}{"file": "/var/log/adpm/a.log", "level": "info"}}); err != nil {
		t.Fatal(err)
	}
}
