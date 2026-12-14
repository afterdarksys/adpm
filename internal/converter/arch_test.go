package converter

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/archpkg"
	"github.com/afterdarksys/adpm/internal/pkgarchive"
)

func requireArchTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"xz", "zstd", "bsdtar", "bzip2"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
}

func archFixture(t *testing.T, compression string) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{"etc", "usr/bin"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		".PKGINFO":         "pkgname = arch-fixture\npkgver = 1.2.3-2\narch = x86_64\npkgdesc = Test package\ndepend = glibc>=2.0\ndepend = libfoo.so=1-64\noptdepend = docs: Documentation\nbackup = etc/fixture.conf\nprovides = fixture=1.2.3\nconflict = old-fixture\nlicense = MIT\nxdata = pkgtype=pkg\n",
		".INSTALL":         "post_install() { echo must-not-run; }\n",
		".BUILDINFO":       "format = 2\n# original build information\n",
		"etc/fixture.conf": "vendor\n", "usr/bin/fixture": "#!/bin/sh\necho fixture\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("fixture", filepath.Join(dir, "usr/bin/fixture-link")); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "fixture.pkg.tar."+compression)
	if err := pkgarchive.WriteTarCompressed(dir, input, compression); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestArchRoundTripMetadataAndPayload(t *testing.T) {
	requireArchTools(t)
	for _, compression := range []string{"xz", "zstd"} {
		t.Run(compression, func(t *testing.T) {
			input := archFixture(t, compression)
			adpm := filepath.Join(t.TempDir(), "fixture.adpm")
			if err := Convert(ConversionOptions{InPkg: "arch", Input: input, OutPkg: "adpm", Output: adpm}); err != nil {
				t.Fatal(err)
			}
			stage := t.TempDir()
			if err := pkgarchive.ExtractAuto(adpm, stage); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(stage, "META.json"))
			if err != nil {
				t.Fatal(err)
			}
			var meta metadata
			if err := json.Unmarshal(data, &meta); err != nil {
				t.Fatal(err)
			}
			if meta.Version != "1.2.3-2" || meta.Platforms[0] != "linux-x86_64" || meta.Arch == nil || len(meta.Arch.Fields["depend"]) != 2 || meta.Arch.InstallScript == "" {
				t.Fatalf("lost Arch metadata: %+v", meta)
			}
			for _, name := range []string{".PKGINFO", ".INSTALL", ".BUILDINFO"} {
				if _, err := os.Stat(filepath.Join(stage, "payload/linux-x86_64", name)); !os.IsNotExist(err) {
					t.Fatalf("control file leaked into payload: %s", name)
				}
			}
			for _, format := range []string{"arch.xz", "arch.zst"} {
				out := t.TempDir()
				if err := Convert(ConversionOptions{InPkg: "adpm", Input: adpm, OutPkg: format, Output: out}); err != nil {
					t.Fatal(err)
				}
				archive := filepath.Join(out, "arch-fixture-1.2.3-2-x86_64"+archExtension(format))
				restored := t.TempDir()
				if err := pkgarchive.ExtractAuto(archive, restored); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(filepath.Join(restored, ".PKGINFO"))
				if err != nil {
					t.Fatal(err)
				}
				m, err := archpkg.Parse(data)
				if err != nil {
					t.Fatal(err)
				}
				if len(m.Fields["depend"]) != 2 || m.One("backup") != "etc/fixture.conf" {
					t.Fatal("lost native declarations", m)
				}
				for _, name := range []string{".INSTALL", ".BUILDINFO", ".MTREE", "etc/fixture.conf", "usr/bin/fixture-link"} {
					if _, err := os.Lstat(filepath.Join(restored, name)); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestArchOutputFromGenericPayload(t *testing.T) {
	requireArchTools(t)
	_, input := conversionFixture(t)
	out := t.TempDir()
	if err := Convert(ConversionOptions{InPkg: "tgz", Input: input, OutPkg: "arch.xz", Output: out, Name: "plain", Version: "1.0.0", Architecture: "linux-x86_64"}); err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err := pkgarchive.ExtractAuto(filepath.Join(out, "plain-1.0.0-1-x86_64.pkg.tar.xz"), stage); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(stage, ".PKGINFO"))
	m, err := archpkg.Parse(data)
	if err != nil || m.One("pkgver") != "1.0.0-1" {
		t.Fatalf("bad generated metadata: %s %v", data, err)
	}
}

func TestArchInputRejectsBadMetadata(t *testing.T) {
	for _, test := range []struct{ name, metadata string }{
		{"missing", "pkgname = fixture\n"},
		{"duplicate", "pkgname = fixture\npkgname = second\npkgver = 1-1\narch = any\n"},
		{"traversal", "pkgname = fixture\npkgver = 1-1\narch = any\nbackup = ../outside\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, ".PKGINFO"), []byte(test.metadata), 0644)
			input := filepath.Join(t.TempDir(), "bad.tgz")
			if err := pkgarchive.WriteTarGz(dir, input); err != nil {
				t.Fatal(err)
			}
			if err := Convert(ConversionOptions{InPkg: "arch", Input: input, OutPkg: "adpm", Output: t.TempDir()}); err == nil {
				t.Fatal("accepted malformed Arch package")
			}
		})
	}
}

func TestArchEpochRequiresExplicitADPMVersion(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".PKGINFO"), []byte("pkgname = epoch-test\npkgver = 2:1.0-1\narch = any\n"), 0644)
	input := filepath.Join(t.TempDir(), "epoch.tgz")
	if err := pkgarchive.WriteTarGz(dir, input); err != nil {
		t.Fatal(err)
	}
	err := Convert(ConversionOptions{InPkg: "arch", Input: input, OutPkg: "adpm", Output: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--version") {
		t.Fatal("epoch silently reinterpreted", err)
	}
}
