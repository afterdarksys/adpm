package pacmansync

import (
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/nativesync"
)

func fixture(t *testing.T, db, version, vendor string) {
	t.Helper()
	path := filepath.Join(db, "local", "fixture-"+version)
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
	desc := fmt.Sprintf("%%NAME%%\nfixture\n\n%%VERSION%%\n%s\n\n%%ARCH%%\nx86_64\n\n%%INSTALLDATE%%\n100\n", version)
	files := fmt.Sprintf("%%FILES%%\netc/\netc/fixture.conf\n\n%%BACKUP%%\netc/fixture.conf\t%x\n", md5.Sum([]byte(vendor)))
	for name, content := range map[string]string{"desc": desc, "files": files} {
		write(t, filepath.Join(path, name), content)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0640); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (string, string, string, Runner) {
	t.Helper()
	db, root, ledger := t.TempDir(), t.TempDir(), t.TempDir()
	db, _ = filepath.EvalSymlinks(db)
	root, _ = filepath.EvalSymlinks(root)
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	fixture(t, db, "1.0-1", "vendor")
	write(t, filepath.Join(root, "etc/fixture.conf"), "vendor")
	runner := func(_ context.Context, name string, args ...string) ([]byte, int, error) {
		if name == "pacman-conf" && len(args) == 1 {
			if args[0] == "DBPath" {
				return []byte(db + "\n"), 0, nil
			}
			if args[0] == "RootDir" {
				return []byte(root + "\n"), 0, nil
			}
		}
		return nil, 1, fmt.Errorf("unexpected command %s %v", name, args)
	}
	return db, root, ledger, runner
}

func TestPacmanLifecycleAndGuardedAcceptance(t *testing.T) {
	db, root, ledger, runner := setup(t)
	ctx := context.Background()
	path := filepath.Join(root, "etc/fixture.conf")
	s, err := Sync(ctx, ledger, false, runner)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Initial || s.Changes[0].Kind != "discovered" || s.Configs[0].Status != "unchanged" {
		t.Fatalf("initial: %+v", s)
	}
	write(t, path, "local edits")
	write(t, path+".pacnew", "new vendor")
	if err := os.RemoveAll(filepath.Join(db, "local/fixture-1.0-1")); err != nil {
		t.Fatal(err)
	}
	fixture(t, db, "2:2.0-1", "new vendor")
	s, err = Sync(ctx, ledger, false, runner)
	if err != nil {
		t.Fatal(err)
	}
	if s.Changes[0].Kind != "changed" || s.Packages[0].Epoch != "2" || s.Configs[0].PacNew == "" || s.Configs[0].RPMNew != "" {
		t.Fatalf("upgrade: %+v", s)
	}
	write(t, path, "unreviewed edit")
	if _, err := AcceptConfig(ctx, ledger, path, runner); err == nil {
		t.Fatal("accepted stale configuration")
	}
	write(t, path, "local edits")
	backup, err := AcceptConfig(ctx, ledger, path, runner)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(backup)
	if string(content) != "local edits" {
		t.Fatal("missing backup")
	}
	content, _ = os.ReadFile(path)
	if string(content) != "new vendor" {
		t.Fatal("vendor content not applied")
	}
	if err := os.RemoveAll(filepath.Join(db, "local/fixture-2:2.0-1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".pacsave"); err != nil {
		t.Fatal(err)
	}
	s, err = Sync(ctx, ledger, false, runner)
	if err != nil {
		t.Fatal(err)
	}
	if s.Changes[0].Kind != "removed" || !s.Configs[0].Orphaned || s.Configs[0].PacSave == "" {
		t.Fatalf("removal: %+v", s)
	}
}

func TestPacmanCorruptionAndLockPreserveBaseline(t *testing.T) {
	db, _, ledger, runner := setup(t)
	if _, err := Sync(context.Background(), ledger, false, runner); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ledger, "pacman/snapshot.json")
	before, _ := os.ReadFile(path)
	write(t, filepath.Join(db, "db.lck"), "")
	if _, err := Sync(context.Background(), ledger, false, runner); err == nil {
		t.Fatal("ignored transaction lock")
	}
	if err := os.Remove(filepath.Join(db, "db.lck")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(db, "local/fixture-1.0-1/files"), "%FILES%\n../escape\n%BACKUP%\n../escape\t00000000000000000000000000000000\n")
	if _, err := Sync(context.Background(), ledger, false, runner); err == nil {
		t.Fatal("accepted unsafe backup path")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("failed observation overwrote snapshot")
	}
}

func TestPacmanMissingVendorDigestIsUnverifiable(t *testing.T) {
	db, _, ledger, runner := setup(t)
	write(t, filepath.Join(db, "local/fixture-1.0-1/files"), "%FILES%\netc/fixture.conf\n%BACKUP%\netc/fixture.conf\t(null)\n")
	s, err := Sync(context.Background(), ledger, false, runner)
	if err != nil || len(s.Configs) != 1 || s.Configs[0].Status != "unverifiable" {
		t.Fatalf("missing digest: %+v %v", s, err)
	}
}

func TestPacmanUpdatesAndSourceMismatch(t *testing.T) {
	db, root, ledger, base := setup(t)
	for _, code := range []int{0, 2, 1} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			runner := func(ctx context.Context, name string, args ...string) ([]byte, int, error) {
				if name != "checkupdates" {
					return base(ctx, name, args...)
				}
				if code == 0 {
					return []byte("fixture 1.0-1 -> 2:2.0-1\n"), 0, nil
				}
				return nil, code, errors.New("native exit")
			}
			s, err := Sync(context.Background(), ledger, true, runner)
			if code == 1 {
				if err == nil || s.UpdatesChecked || s.UpdateError == "" {
					t.Fatalf("masked update error: %+v %v", s, err)
				}
			} else if err != nil || !s.UpdatesChecked || (code == 0 && len(s.Updates) != 1) {
				t.Fatalf("updates: %+v %v", s, err)
			}
		})
	}
	other := DatabaseBackend(db, root+"-other")
	if _, err := nativesync.Sync(context.Background(), ledger, false, base, other); err == nil || !strings.Contains(err.Error(), "source differs") {
		t.Fatal("mixed native databases", err)
	}
}
