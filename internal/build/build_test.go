package build

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/sign"
)

func executable(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("\x7fELFbinary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSelectCompression(t *testing.T) {
	got, err := SelectCompression("", false, false)
	if err != nil || got != "zstd" {
		t.Fatalf("default = %q (%v)", got, err)
	}
	got, err = SelectCompression("gzip", false, false)
	if err != nil || got != "gzip" {
		t.Fatalf("configured = %q (%v)", got, err)
	}
	got, err = SelectCompression("zstd", false, true)
	if err != nil || got != "bzip2" {
		t.Fatalf("legacy = %q (%v)", got, err)
	}
	if _, err = SelectCompression("xz", true, true); err == nil {
		t.Fatal("legacy accepted a conflicting --compress value")
	}
}

func TestDefaultArchiveIsZstd(t *testing.T) {
	if _, err := exec.LookPath("zstd"); err != nil {
		t.Skip("zstd unavailable")
	}
	result, err := Build(Options{
		Name: "fixture", Version: "1.0.0", Output: t.TempDir(), Platform: "linux-x86_64", Record: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	magic, err := os.ReadFile(result.Archive)
	if err != nil {
		t.Fatal(err)
	}
	if len(magic) < 4 || magic[0] != 0x28 || magic[1] != 0xb5 || magic[2] != 0x2f || magic[3] != 0xfd {
		t.Fatalf("magic = %x", magic[:4])
	}
}

func TestBuildSignsWithEd25519Key(t *testing.T) {
	key, err := sign.Generate("build")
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
	result, err := Build(Options{
		Name: "signed", Version: "1.0.0", Output: t.TempDir(), Platform: "linux-x86_64",
		Compress: "gzip", Record: false, Sign: true, Key: privatePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	trust := t.TempDir()
	if _, err := sign.InstallTrusted(publicPath, trust); err != nil {
		t.Fatal(err)
	}
	if _, err := sign.Verify(result.Archive, "", []string{trust}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestCopyPayloadPreservesMode(t *testing.T) {
	src := executable(t, "app")
	dst := filepath.Join(t.TempDir(), "copied")
	if err := CopyPayload(src, dst); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o100 == 0 {
		t.Fatalf("mode = %o", info.Mode())
	}
	body, err := os.ReadFile(dst)
	if err != nil || string(body) != "\x7fELFbinary" {
		t.Fatalf("payload = %q (%v)", body, err)
	}
}

func TestDependencyMetadataParsesConstraints(t *testing.T) {
	result, err := Build(Options{
		Name: "fixture", Version: "1.2.3", Output: t.TempDir(), Platform: "linux-x86_64",
		Compress: "gzip", Record: false, Dependencies: []string{"base@>=2.0", "exact=1.4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dependencies := result.Metadata["dependencies"].(map[string]any)
	if dependencies["base"].(map[string]any)["version"] != ">=2.0" {
		t.Fatalf("base = %v", dependencies["base"])
	}
	if dependencies["exact"].(map[string]any)["version"] != "=1.4" {
		t.Fatalf("exact = %v", dependencies["exact"])
	}
	extracted := t.TempDir()
	if err := pkgarchive.ExtractAuto(result.Archive, extracted); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(extracted, ".ADPM_STATE.py")); !os.IsNotExist(err) {
		t.Fatal("archive still embeds the Python state tool")
	}
}

func TestLinuxAndMachOParsers(t *testing.T) {
	resolved, unresolved := ParseLDD("libfoo.so.1 => /opt/vendor/lib/libfoo.so.1 (0x1)\nlibmissing.so => not found\n/lib64/ld-linux-x86-64.so.2 (0x2)\n")
	if len(resolved) != 2 || resolved[0] != "/opt/vendor/lib/libfoo.so.1" || resolved[1] != "/lib64/ld-linux-x86-64.so.2" {
		t.Fatalf("resolved = %v", resolved)
	}
	if len(unresolved) != 1 || unresolved[0] != "libmissing.so" {
		t.Fatalf("unresolved = %v", unresolved)
	}
	resolved, unresolved = ParseOtool("app:\n\t/opt/vendor/lib/libfoo.dylib (compatibility version 1.0.0)\n\t@rpath/libbar.dylib (compatibility version 1.0.0)\n\t/usr/lib/libSystem.B.dylib (compatibility version 1.0.0)\n")
	if resolved[0] != "/opt/vendor/lib/libfoo.dylib" || unresolved[0] != "@rpath/libbar.dylib" {
		t.Fatalf("otool resolved=%v unresolved=%v", resolved, unresolved)
	}
	if got := ParseReadelf(" 0x0000000000000001 (NEEDED) Shared library: [libssl.so.3]\n"); len(got) != 1 || got[0] != "libssl.so.3" {
		t.Fatalf("readelf = %v", got)
	}
	if !IsSystemLibrary("/lib/x86_64-linux-gnu/libc.so.6", "linux-x86_64") ||
		!IsSystemLibrary("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", "darwin-arm64") ||
		IsSystemLibrary("/opt/vendor/lib/libfoo.so", "linux-x86_64") {
		t.Fatal("system library classification mismatch")
	}
}

func TestRecursiveDetectionExcludesSystemLibraries(t *testing.T) {
	app := executable(t, "app")
	vendor := executable(t, "libvendor.so")
	system := "/usr/lib/libSystem.B.dylib"
	report, err := DetectNative([]string{app}, "linux-x86_64", func(path string) ([]string, []string, error) {
		if path == app {
			return []string{vendor, system}, []string{"libmissing.so"}, nil
		}
		return nil, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Bundled) != 1 || report.Bundled[0] != vendor {
		t.Fatalf("bundled = %v", report.Bundled)
	}
	if len(report.Excluded) != 1 || report.Excluded[0] != system {
		t.Fatalf("excluded = %v", report.Excluded)
	}
	if len(report.Unresolved) != 1 || report.Unresolved[0] != "libmissing.so" {
		t.Fatalf("unresolved = %v", report.Unresolved)
	}
}

func TestRelocationCommands(t *testing.T) {
	binary := executable(t, "app")
	library := executable(t, "libfoo.so")
	var commands [][]string
	runner := CommandRunner{
		LookPath: func(string) (string, error) { return "/usr/bin/patchelf", nil },
		Run: func(argv []string) error {
			commands = append(commands, append([]string(nil), argv...))
			return nil
		},
	}
	if err := Relocate([]string{binary}, []string{library}, "linux-x86_64", runner); err != nil {
		t.Fatal(err)
	}
	if !hasCommand(commands, []string{"/usr/bin/patchelf", "--set-rpath", "$ORIGIN/../lib", binary}) ||
		!hasCommand(commands, []string{"/usr/bin/patchelf", "--set-rpath", "$ORIGIN", library}) {
		t.Fatalf("commands = %v", commands)
	}
	if err := Relocate(nil, nil, "linux-x86_64", CommandRunner{
		LookPath: func(string) (string, error) { return "", errors.New("missing") },
	}); err == nil || !stringsContains(err.Error(), "patchelf") {
		t.Fatalf("expected missing patchelf, got %v", err)
	}

	binary = executable(t, "app")
	library = executable(t, "libfoo.dylib")
	commands = nil
	runner = CommandRunner{
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Run: func(argv []string) error {
			commands = append(commands, append([]string(nil), argv...))
			return nil
		},
		References: func(string) ([]string, error) {
			return []string{"/opt/vendor/lib/libfoo.dylib"}, nil
		},
	}
	if err := Relocate([]string{binary}, []string{library}, "darwin-arm64", runner); err != nil {
		t.Fatal(err)
	}
	if !hasCommand(commands, []string{"/usr/bin/install_name_tool", "-change", "/opt/vendor/lib/libfoo.dylib", "@loader_path/../lib/libfoo.dylib", binary}) ||
		!hasCommand(commands, []string{"/usr/bin/install_name_tool", "-id", "@rpath/libfoo.dylib", library}) {
		t.Fatalf("commands = %v", commands)
	}
}

func TestSourceProvenanceRecordsExplicitSource(t *testing.T) {
	source := t.TempDir()
	previous := lookupGit
	lookupGit = func(dir string, args ...string) string {
		switch args[0] {
		case "remote":
			return "git@example/repo"
		case "rev-parse":
			return "deadbeef"
		default:
			return ""
		}
	}
	t.Cleanup(func() { lookupGit = previous })
	provenance, err := BuildProvenance(nil, nil, source, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if provenance["source_kind"] != "source" || provenance["source_url"] != "git@example/repo" ||
		provenance["source_ref"] != "deadbeef" || provenance["source_dirty"] != false {
		t.Fatalf("provenance = %v", provenance)
	}
}

func hasCommand(commands [][]string, want []string) bool {
	for _, command := range commands {
		if len(command) != len(want) {
			continue
		}
		match := true
		for i := range want {
			if command[i] != want[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func stringsContains(value, part string) bool {
	return len(value) >= len(part) && (value == part || len(part) == 0 || contains(value, part))
}

func contains(value, part string) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return true
		}
	}
	return false
}

func TestBuildRejectsInvalidHookSource(t *testing.T) {
	for _, source := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		_, err := Build(Options{Name: "bad-hook", Version: "1", Output: t.TempDir(), Compress: "gzip", Preinstall: source})
		if err == nil {
			t.Fatalf("accepted invalid hook source %s", source)
		}
	}
}

func TestDistroDependencyDeclarations(t *testing.T) {
	result, err := Build(Options{Name: "runtime", Version: "1.2", Output: t.TempDir(), Compress: "gzip", Dependencies: []string{"libc@>=1, <2"}, BuildDependencies: []string{"compiler@>=3"}, Provides: []string{"shell=1"}, Conflicts: []string{"other-shell"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Metadata["provides"].(map[string]any)["shell"] != "1" {
		t.Fatal("missing capability")
	}
	if result.Metadata["build_dependencies"].(map[string]any)["compiler"] != ">=3" {
		t.Fatal("missing build dependency")
	}
	if _, ok := result.Metadata["dependencies"].(map[string]any)["compiler"]; ok {
		t.Fatal("build requirement leaked into runtime dependencies")
	}
	for _, options := range []Options{{Dependencies: []string{"libc@^1"}}, {Provides: []string{"shell"}}} {
		options.Name = "invalid"
		options.Version = "1"
		options.Output = t.TempDir()
		options.Compress = "gzip"
		if _, err := Build(options); err == nil {
			t.Fatal("accepted invalid declaration")
		}
	}
}
