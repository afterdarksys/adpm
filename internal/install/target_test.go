package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/build"
	"github.com/afterdarksys/adpm/internal/state"
)

func TestTargetRootPreservesPayloadAndLedger(t *testing.T) {
	root := t.TempDir()
	payload := t.TempDir()
	path := filepath.Join(payload, "usr", "bin", "app")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("app"), 0755); err != nil {
		t.Fatal(err)
	}
	result, err := build.Build(build.Options{Name: "os-base", Version: "1", Output: t.TempDir(), Compress: "gzip", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Root: root}
	if err := opts.Install(result.Archive); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "usr/bin/app")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "bin/app")); !os.IsNotExist(err) {
		t.Fatal("payload flattened")
	}
	db, prefix, err := opts.paths()
	if err != nil {
		t.Fatal(err)
	}
	record, err := state.ReadInstalled(db, "os-base")
	if err != nil || record == nil {
		t.Fatalf("ledger %v %v", record, err)
	}
	if !strings.HasPrefix(db, prefix+string(filepath.Separator)) {
		t.Fatal("database outside root")
	}
	if err := opts.Uninstall("os-base"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "usr/bin/app")); !os.IsNotExist(err) {
		t.Fatal("uninstall missed root")
	}
}

func TestInterruptedTransactionRecovery(t *testing.T) {
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	archive := hookArchive(t, "1", "", "")
	if err := opts.Install(archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(opts.Prefix, "bin/app")
	fresh := filepath.Join(opts.Prefix, "bin/new")
	record, err := state.ReadInstalled(opts.DB, "hooks")
	if err != nil {
		t.Fatal(err)
	}
	// A panic simulates an interrupted process after the durable journal exists.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected interruption")
			}
		}()
		_ = opts.transaction(opts.DB, opts.Prefix, "hooks", "2", []string{target, fresh}, record, func() error {
			if err := os.WriteFile(target, []byte("broken"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fresh, []byte("new"), 0755); err != nil {
				t.Fatal(err)
			}
			if _, err := state.RecordRemove(opts.DB, "hooks", nil); err != nil {
				t.Fatal(err)
			}
			panic("power loss")
		})
	}()
	if err := opts.Install(archive); err == nil || !strings.Contains(err.Error(), "--recover") {
		t.Fatalf("pending accepted: %v", err)
	}
	if err := opts.Recover(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "1" {
		t.Fatalf("restore: %s %v", content, err)
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Fatal("new file survived")
	}
	record, err = state.ReadInstalled(opts.DB, "hooks")
	if err != nil || record == nil || record["version"] != "1" {
		t.Fatalf("record %v %v", record, err)
	}
	owners, err := state.ReadOwners(opts.DB)
	if err != nil {
		t.Fatal(err)
	}
	if owners["files"].(map[string]any)[target] == nil {
		t.Fatal("ownership not restored")
	}
}

func TestTargetRejectsEscapingLedgerAndStatePayload(t *testing.T) {
	opts := Options{Root: t.TempDir()}
	db, prefix, err := opts.paths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(db, "installed"), 0755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "keep")
	if err := os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	record := map[string]any{"name": "evil", "version": "1", "files": []string{outside}}
	encoded, _ := json.Marshal(record)
	if err := os.WriteFile(filepath.Join(db, "installed/evil.json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if err := opts.Uninstall("evil"); err == nil {
		t.Fatal("outside record accepted")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.mapPayload("var/lib/adpm/owners.json"); err == nil {
		t.Fatal("state payload accepted")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(prefix, "etc")); err != nil {
		t.Fatal(err)
	}
	if _, err := safeJoin(prefix, "etc/config"); err == nil {
		t.Fatal("symlink parent accepted")
	}
}

func TestHookPreferenceAndUnavailableFallback(t *testing.T) {
	root := t.TempDir()
	runtimes := t.TempDir()
	t.Setenv("PATH", runtimes)
	for _, ext := range []string{".sash", ".sh", ".py"} {
		if err := os.WriteFile(filepath.Join(root, "PREINSTALL"+ext), []byte("unused"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{}
	if _, err := opts.selectHook(root, "PREINSTALL"); err == nil {
		t.Fatal("missing runtimes accepted")
	}
	for _, rt := range []struct{ name, file string }{{"python3", "PREINSTALL.py"}, {"bash", "PREINSTALL.sh"}, {"sash", "PREINSTALL.sash"}} {
		if err := os.WriteFile(filepath.Join(runtimes, rt.name), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
		h, err := opts.selectHook(root, "PREINSTALL")
		if err != nil || h.file != rt.file {
			t.Fatalf("selected %+v %v", h, err)
		}
	}
}

func TestFailedPreferredHookDoesNotRunFallback(t *testing.T) {
	root := t.TempDir()
	runtimes := t.TempDir()
	t.Setenv("PATH", runtimes)
	for _, rt := range []string{"sash", "bash"} {
		script := "#!/bin/sh\nexit 42\n"
		if rt == "bash" {
			script = "#!/bin/sh\nexit 0\n"
		}
		if err := os.WriteFile(filepath.Join(runtimes, rt), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, ext := range []string{".sash", ".sh"} {
		if err := os.WriteFile(filepath.Join(root, "PREINSTALL"+ext), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	err := opts.runHook(root, "PREINSTALL.sh", opts.DB, opts.Prefix, "linux-x86_64", "test", "1", "install")
	if err == nil || !strings.Contains(err.Error(), "42") {
		t.Fatalf("failure fell back: %v", err)
	}
}

func TestMovedTargetRebasesOwnershipAndRollback(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "original")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	opts := Options{Root: root}
	if err := opts.Install(hookArchive(t, "1", "", "")); err != nil {
		t.Fatal(err)
	}
	if err := opts.Upgrade(hookArchive(t, "2", "", "")); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	opts.Root = moved
	if err := opts.Rollback("hooks"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(moved, "bin/app"))
	if err != nil || string(data) != "1" {
		t.Fatalf("rollback %s %v", data, err)
	}
	if err := opts.Uninstall("hooks"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(moved, "bin/app")); !os.IsNotExist(err) {
		t.Fatal("uninstall missed moved root")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("wrote original mount path")
	}
}

func TestRealSashRootInstall(t *testing.T) {
	executable := os.Getenv("ADPM_TEST_SASH")
	if executable == "" {
		t.Skip("set ADPM_TEST_SASH to exercise the real sash runtime")
	}
	dir := t.TempDir()
	post := filepath.Join(dir, "post.sash")
	script := `set -e
let root = (getenv ADPM_ROOT)
fs mkdir "$root/etc/base" 0755
fs write "$root/etc/base/config" "enabled=true\n" 0644
`
	if err := os.WriteFile(post, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	archive, err := build.Build(build.Options{Name: "sash-native", Version: "1", Output: dir, Compress: "gzip", Postinstall: post})
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(executable, filepath.Join(bin, "sash")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin) // No bash, Python, or coreutils available to the hook.
	opts := Options{Root: t.TempDir()}
	if err := opts.Install(archive.Archive); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(filepath.Join(opts.Root, "etc/base/config"))
	if err != nil || string(contents) != "enabled=true\n" {
		t.Fatalf("native hook %q %v", contents, err)
	}
}
