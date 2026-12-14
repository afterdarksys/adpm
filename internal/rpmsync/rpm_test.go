package rpmsync

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/afterdarksys/adpm/internal/nativesync"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(path, version, content string) string {
	return fmt.Sprintf("P\tapp\t1\t%s\t2\tx86_64\t100\t8\nF\t%s\t17\t%s\nF\t/usr/bin/app\t0\tdeadbeef\n", version, path, sha([]byte(content)))
}

func runnerFor(data *string) Runner {
	return func(_ context.Context, name string, args ...string) ([]byte, int, error) {
		if name != "rpm" || len(args) != 3 || args[0] != "-qa" || args[2] != query {
			return nil, 1, fmt.Errorf("unexpected invocation: %s %v", name, args)
		}
		return []byte(*data), 0, nil
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0640); err != nil {
		t.Fatal(err)
	}
}

func TestSyncLifecycleAndOrphanConfigs(t *testing.T) {
	db, dir := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, "app.conf")
	write(t, path, "original")
	data := fixture(path, "1.0", "original")
	runner := runnerFor(&data)
	s, err := Sync(context.Background(), db, false, runner)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Initial || len(s.Changes) != 1 || s.Changes[0].Kind != "discovered" || s.Configs[0].Status != "unchanged" {
		t.Fatalf("bad initial snapshot: %+v", s)
	}
	write(t, path, "local edits")
	write(t, path+".rpmnew", "new vendor")
	data = fixture(path, "2.0", "new vendor")
	s, err = Sync(context.Background(), db, false, runner)
	if err != nil {
		t.Fatal(err)
	}
	if s.Initial || s.Changes[0].Kind != "changed" || s.Configs[0].Status != "modified" || s.Configs[0].RPMNew == "" {
		t.Fatalf("bad upgrade snapshot: %+v", s)
	}
	data = ""
	if err := os.Rename(path, path+".rpmsave"); err != nil {
		t.Fatal(err)
	}
	s, err = Sync(context.Background(), db, false, runner)
	if err != nil {
		t.Fatal(err)
	}
	if s.Changes[0].Kind != "removed" || len(s.Configs) != 1 || !s.Configs[0].Orphaned || s.Configs[0].RPMSave == "" {
		t.Fatalf("lost orphan: %+v", s)
	}
	for _, suffix := range []string{".rpmsave", ".rpmnew"} {
		if err := os.Remove(path + suffix); err != nil {
			t.Fatal(err)
		}
	}
	s, err = Sync(context.Background(), db, false, runner)
	if err != nil || len(s.Configs) != 0 || len(s.Changes) != 0 {
		t.Fatalf("orphan cleanup: %+v %v", s, err)
	}
}

func TestFailedAndConcurrentQueriesPreserveSnapshot(t *testing.T) {
	db := t.TempDir()
	data := "P\tapp\t0\t1\t1\tx86_64\t100\t8\n"
	if _, err := Sync(context.Background(), db, false, runnerFor(&data)); err != nil {
		t.Fatal(err)
	}
	baseline, _ := os.ReadFile(filepath.Join(db, "rpm", "snapshot.json"))
	for _, mode := range []string{"failure", "malformed", "concurrent"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			runner := func(context.Context, string, ...string) ([]byte, int, error) {
				calls++
				if mode == "failure" {
					return nil, 1, errors.New("rpm failed")
				}
				if mode == "malformed" {
					return []byte("bad data"), 0, nil
				}
				if calls == 2 {
					return []byte(""), 0, nil
				}
				return []byte(data), 0, nil
			}
			if _, err := Sync(context.Background(), db, false, runner); err == nil {
				t.Fatal("expected failure")
			}
			actual, _ := os.ReadFile(filepath.Join(db, "rpm", "snapshot.json"))
			if string(actual) != string(baseline) {
				t.Fatal("failed observation changed baseline")
			}
		})
	}
}

func TestMultipleVersionsAndArchitectures(t *testing.T) {
	data := "P\tkernel\t0\t1\t1\tx86_64\t100\t8\nP\tkernel\t0\t2\t1\tx86_64\t200\t8\nP\tlib\t2\t1\t1\ti686\t100\t8\nP\tlib\t2\t1\t1\tx86_64\t100\t8\n"
	packages, _, err := parse([]byte(data))
	if err != nil || len(packages) != 4 {
		t.Fatalf("%v %v", packages, err)
	}
	change := nativesync.Changes(packages, packages[1:], false)
	if len(change) != 1 || change[0].Kind != "changed" || len(change[0].Before) != 2 || len(change[0].After) != 1 {
		t.Fatalf("lost installonly versions: %+v", change)
	}
}

func TestUpdateExitCodesAndErrors(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "dnf"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	data := "P\tapp\t1\t1\t1\tx86_64\t100\t8\n"
	for _, code := range []int{0, 100, 1} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			runner := func(ctx context.Context, name string, args ...string) ([]byte, int, error) {
				if name == "rpm" {
					return runnerFor(&data)(ctx, name, args...)
				}
				if code == 0 {
					return nil, 0, nil
				}
				if code == 100 {
					return []byte("\napp.x86_64 1:2-1 updates\n"), 100, errors.New("exit 100")
				}
				return nil, 1, errors.New("repository unavailable")
			}
			db := t.TempDir()
			s, err := Sync(context.Background(), db, true, runner)
			if code == 1 {
				if err == nil || s.UpdatesChecked || s.UpdateError == "" {
					t.Fatalf("masked repository failure: %+v %v", s, err)
				}
			} else if err != nil || !s.UpdatesChecked || (code == 100 && len(s.Updates) != 1) {
				t.Fatalf("unexpected result: %+v %v", s, err)
			}
			if _, err := Load(db); err != nil {
				t.Fatal("inventory must persist on update errors", err)
			}
		})
	}
}

func TestConfigInspectionDoesNotFollowSymlinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := os.Symlink("/etc/passwd", path); err != nil {
		t.Fatal(err)
	}
	c := nativesync.Inspect(Config{Path: path, Algorithm: 8})
	if c.Status != "unreadable" || c.SHA256 != "" {
		t.Fatalf("followed symlink: %+v", c)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write(t, path, "data")
	c = nativesync.Inspect(Config{Path: path, Algorithm: 999, Digest: "abc"})
	if c.Status != "unverifiable" {
		t.Fatalf("unsupported digest considered verified: %+v", c)
	}
}

func TestAcceptConfigBackupAndStaleGuard(t *testing.T) {
	for _, mode := range []string{"apply", "stale-current", "stale-vendor", "removed", "symlink", "hardlink"} {
		t.Run(mode, func(t *testing.T) {
			db, dir := t.TempDir(), t.TempDir()
			path := filepath.Join(dir, "app.conf")
			write(t, path, "local edits")
			write(t, path+".rpmnew", "new")
			data := fixture(path, "2", "new")
			runner := runnerFor(&data)
			if _, err := Sync(context.Background(), db, false, runner); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "stale-current":
				write(t, path, "more edits")
			case "stale-vendor":
				write(t, path+".rpmnew", "newer")
			case "removed":
				data = ""
			case "symlink":
				if err := os.Rename(path, path+".real"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path+".real", path); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, path+".link"); err != nil {
					t.Fatal(err)
				}
			}
			backup, err := AcceptConfig(context.Background(), db, path, runner)
			if mode != "apply" {
				if err == nil {
					t.Fatal("expected guarded refusal")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			actual, _ := os.ReadFile(path)
			original, _ := os.ReadFile(backup)
			if string(actual) != "new" || string(original) != "local edits" {
				t.Fatalf("bad apply/backup: %q %q", actual, original)
			}
			info, _ := os.Stat(path)
			binfo, _ := os.Stat(backup)
			if info.Mode().Perm() != 0640 || binfo.Mode().Perm() != 0600 {
				t.Fatal("permissions changed")
			}
			if _, err := AcceptConfig(context.Background(), db, path, runner); err == nil || !strings.Contains(err.Error(), "changed since") {
				t.Fatal("stale snapshot accepted twice", err)
			}
		})
	}
}

func sha(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
