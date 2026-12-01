package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/state"
)

func permissionFixture(t *testing.T) (Options, string) {
	t.Helper()
	p, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	o := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	if err := o.Install(archiveWith(t, "perms", "1", p, "tool", "original", nil)); err != nil {
		t.Fatal(err)
	}
	return o, filepath.Join(o.Prefix, "bin", "tool")
}

func TestPermissionsAuditRepairAndHistory(t *testing.T) {
	o, path := permissionFixture(t)
	fs, err := o.AuditPermissions("", false)
	if err != nil || len(fs) != 0 {
		t.Fatalf("clean: %v %v", fs, err)
	}
	if err := os.Chmod(path, 0777); err != nil {
		t.Fatal(err)
	}
	fs, err = o.AuditPermissions("perms", false)
	if err != nil || len(fs) != 1 || fs[0].Repaired {
		t.Fatalf("audit: %v %v", fs, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0777 {
		t.Fatal("audit mutated file")
	}
	fs, err = o.AuditPermissions("perms", true)
	if err != nil || len(fs) != 1 || !fs[0].Repaired {
		t.Fatalf("repair: %v %v", fs, err)
	}
	info, _ = os.Stat(path)
	if info.Mode().Perm() != 0755 {
		t.Fatal("wrong repair mode")
	}
	history, err := state.ReadHistory(o.DB, "perms")
	if err != nil || history[len(history)-1]["action"] != "permissions-repair" {
		t.Fatalf("history: %v %v", history, err)
	}
}

func TestPermissionsRefuseUnsafeRepair(t *testing.T) {
	for _, scenario := range []string{"content", "symlink", "parent-symlink", "hardlink", "parent-mode", "missing", "special"} {
		t.Run(scenario, func(t *testing.T) {
			o, path := permissionFixture(t)
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "content":
				if err := os.WriteFile(path, []byte("modified"), 0755); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				os.Remove(path)
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			case "parent-symlink":
				os.Remove(path)
				os.Remove(filepath.Dir(path))
				if err := os.Symlink(filepath.Dir(outside), filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(o.Prefix, "alias")); err != nil {
					t.Fatal(err)
				}
			case "parent-mode":
				if err := os.Chmod(filepath.Dir(path), 0777); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(filepath.Dir(path), 0755)
			case "missing":
				os.Remove(path)
			case "special":
				os.Remove(path)
				if err := os.Mkdir(path, 0755); err != nil {
					t.Fatal(err)
				}
			}
			fs, err := o.AuditPermissions("", true)
			if err != nil || len(fs) == 0 || fs[0].Repaired {
				t.Fatalf("unsafe repair: %v %v", fs, err)
			}
			b, _ := os.ReadFile(outside)
			info, _ := os.Stat(outside)
			if string(b) != "outside" || info.Mode().Perm() != 0600 {
				t.Fatal("outside file changed")
			}
		})
	}
}

func TestPermissionsLegacyAndUntrustedDatabase(t *testing.T) {
	o, _ := permissionFixture(t)
	record, err := state.ReadInstalled(o.DB, "perms")
	if err != nil {
		t.Fatal(err)
	}
	delete(record, "permissions")
	b, _ := json.Marshal(record)
	path := filepath.Join(o.DB, "installed", "perms.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	fs, err := o.AuditPermissions("", true)
	if err != nil || len(fs) != 1 || !strings.Contains(fs[0].Problem, "missing permission baseline") {
		t.Fatalf("legacy: %v %v", fs, err)
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := o.AuditPermissions("", true); err == nil {
		t.Fatal("trusted writable database")
	}
}

func TestAtomicInstallDoesNotOverwriteHardlink(t *testing.T) {
	dir := t.TempDir()
	src, target, other := filepath.Join(dir, "src"), filepath.Join(dir, "target"), filepath.Join(dir, "other")
	os.WriteFile(src, []byte("new"), 0600)
	os.WriteFile(other, []byte("old"), 0600)
	if err := os.Link(other, target); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, target, 0755); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(other)
	info, _ := os.Stat(other)
	if string(b) != "old" || info.Mode().Perm() != 0600 {
		t.Fatal("modified hardlink victim")
	}
}

func TestPermissionsSurviveUpgradeRollback(t *testing.T) {
	o, _ := permissionFixture(t)
	p, _ := Platform()
	if err := o.Upgrade(archiveWith(t, "perms", "2", p, "tool", "new", nil)); err != nil {
		t.Fatal(err)
	}
	if err := o.Rollback("perms"); err != nil {
		t.Fatal(err)
	}
	fs, err := o.AuditPermissions("", false)
	if err != nil || len(fs) != 0 {
		t.Fatalf("rollback baseline: %v %v", fs, err)
	}
}

func TestUnsafePostHookPermissionsRollBack(t *testing.T) {
	o := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	if err := o.Install(hookArchive(t, "1", "", "")); err != nil {
		t.Fatal(err)
	}
	bad := hookArchive(t, "2", "", "chmod 777 \"$ADPM_PREFIX/bin/app\"\n")
	if err := o.Upgrade(bad); err == nil || !strings.Contains(err.Error(), "unsafe permissions") {
		t.Fatalf("unsafe hook committed: %v", err)
	}
	fs, err := o.AuditPermissions("", false)
	if err != nil || len(fs) != 0 {
		t.Fatalf("failed install recovery: %v %v", fs, err)
	}
	b, _ := os.ReadFile(filepath.Join(o.Prefix, "bin/app"))
	if string(b) != "1" {
		t.Fatal("old content not restored")
	}
}

func TestPermissionBaselineAfterRootMove(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "original")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	o := Options{Root: root}
	if err := o.Install(hookArchive(t, "1", "", "")); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	o.Root = moved
	fs, err := o.AuditPermissions("", false)
	if err != nil || len(fs) != 0 {
		t.Fatalf("moved baseline: %v %v", fs, err)
	}
	if err := os.Chmod(filepath.Join(moved, "bin/app"), 0700); err != nil {
		t.Fatal(err)
	}
	fs, err = o.AuditPermissions("", true)
	if err != nil || len(fs) != 1 || !fs[0].Repaired {
		t.Fatalf("moved repair: %v %v", fs, err)
	}
}

func TestDirectoryDriftRequiresReview(t *testing.T) {
	o, path := permissionFixture(t)
	if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	fs, err := o.AuditPermissions("", true)
	if err != nil || len(fs) != 1 || fs[0].Repaired || !strings.Contains(fs[0].Problem, "directory") {
		t.Fatalf("directory: %v %v", fs, err)
	}
	info, _ := os.Stat(filepath.Dir(path))
	if info.Mode().Perm() != 0700 {
		t.Fatal("shared directory modified")
	}
}

func TestTamperedRollbackRefusedBeforeRemoval(t *testing.T) {
	o, path := permissionFixture(t)
	p, _ := Platform()
	if err := o.Upgrade(archiveWith(t, "perms", "2", p, "tool", "new", nil)); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(o.DB, "rollback/perms/files/0")
	if err := os.WriteFile(backup, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := o.Rollback("perms"); err == nil {
		t.Fatal("tampered rollback accepted")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "new" {
		t.Fatal("current install removed before snapshot validation")
	}
}
