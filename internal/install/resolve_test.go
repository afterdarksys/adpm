package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/afterdarksys/adpm/internal/sign"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/state"
)

func catalogWith(t *testing.T, archives ...string) string {
	t.Helper()
	dir := t.TempDir()
	var entries []map[string]any
	for i, archive := range archives {
		name := fmt.Sprintf("%d.adpm", i)
		dest := filepath.Join(dir, name)
		if err := copyFile(archive, dest, 0600); err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		if err := pkgarchive.ExtractAuto(archive, root); err != nil {
			t.Fatal(err)
		}
		meta, err := readMeta(root)
		if err != nil {
			t.Fatal(err)
		}
		sum, err := fileSHA256(dest)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, map[string]any{"name": meta["name"], "version": meta["version"], "metadata": meta, "dist_path": name, "sha256": sum})
	}
	data, _ := json.Marshal(map[string]any{"packages": entries})
	if err := os.WriteFile(filepath.Join(dir, "index.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}
func needs(name, c string) map[string]any {
	return map[string]any{"dependencies": map[string]any{name: map[string]any{"type": "adpm", "version": c}}}
}
func TestResolvedInstallAndReverseProtection(t *testing.T) {
	platform, _ := Platform()
	var output bytes.Buffer
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir(), Stdout: &output}
	base := archiveWith(t, "base", "1", platform, "base", "base", nil)
	app := archiveWith(t, "app", "1", platform, "app", "app", needs("base", ">=1, <2"))
	repo := catalogWith(t, app, base)
	if err := opts.ResolveInstall([]string{"app"}, []string{repo}, true); err != nil {
		t.Fatal(err)
	}
	if records, err := state.ListInstalled(opts.DB); err != nil || len(records) != 0 {
		t.Fatalf("plan installed packages: %v %v", records, err)
	}
	if !strings.Contains(output.String(), "sha256") {
		t.Fatal("plan missing hashes")
	}
	if err := opts.ResolveInstall([]string{"app"}, []string{repo}, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"base", "app"} {
		if _, err := os.Stat(filepath.Join(opts.Prefix, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	record, err := state.ReadInstalled(opts.DB, "app")
	if err != nil || record["dependencies"] == nil {
		t.Fatalf("dependencies not recorded: %v %v", record, err)
	}
	if err := opts.Uninstall("base"); err == nil {
		t.Fatal("removed required base")
	}
	base2 := archiveWith(t, "base", "2", platform, "base", "two", nil)
	if err := opts.Upgrade(base2); err == nil {
		t.Fatal("broke app on upgrade")
	}
	app2 := archiveWith(t, "app", "2", platform, "app", "two", needs("base", ">=2"))
	if err := opts.ResolveInstall([]string{"app@=2"}, []string{catalogWith(t, app2, base2)}, false); err != nil {
		t.Fatal(err)
	}
	if err := opts.Uninstall("app"); err != nil {
		t.Fatal(err)
	}
	if err := opts.Uninstall("base"); err != nil {
		t.Fatal(err)
	}
}
func TestResolvedTransactionRestoresWholeSet(t *testing.T) {
	platform, _ := Platform()
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	base1 := archiveWith(t, "base", "1", platform, "base", "old", nil)
	if err := opts.Install(base1); err != nil {
		t.Fatal(err)
	}
	base2 := archiveWith(t, "base", "2", platform, "base", "new", nil)
	// hooks sorts after base, so failure occurs after a committed-looking first package.
	failure := hookArchive(t, "1", "", "exit 19")
	repo := catalogWith(t, base2, failure)
	err := opts.ResolveInstall([]string{"base@=2", "hooks"}, []string{repo}, false)
	if err == nil || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("%v", err)
	}
	data, err := os.ReadFile(filepath.Join(opts.Prefix, "bin", "base"))
	if err != nil || string(data) != "old" {
		t.Fatalf("file not restored: %s %v", data, err)
	}
	record, err := state.ReadInstalled(opts.DB, "base")
	if err != nil || record["version"] != "1" {
		t.Fatalf("ledger not restored: %v %v", record, err)
	}
	if record, err := state.ReadInstalled(opts.DB, "hooks"); err != nil || record != nil {
		t.Fatalf("partial install: %v %v", record, err)
	}
	if err := checkPending(opts.DB); err != nil {
		t.Fatal(err)
	}
}
func TestResolvedPreflightFailures(t *testing.T) {
	platform, _ := Platform()
	for _, kind := range []string{"checksum", "metadata", "collision", "signature"} {
		t.Run(kind, func(t *testing.T) {
			opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
			a := archiveWith(t, "a", "1", platform, "shared", "a", nil)
			b := archiveWith(t, "b", "1", platform, "shared", "b", nil)
			repo := catalogWith(t, a, b)
			requests := []string{"a"}
			switch kind {
			case "checksum":
				if err := os.WriteFile(filepath.Join(repo, "0.adpm"), []byte("tampered"), 0600); err != nil {
					t.Fatal(err)
				}
			case "metadata":
				path := filepath.Join(repo, "index.json")
				data, _ := os.ReadFile(path)
				data = bytes.ReplaceAll(data, []byte(`"version":"1"`), []byte(`"version":"2"`))
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			case "collision":
				requests = append(requests, "b")
			case "signature":
				opts.VerifyRequired = true
			}
			if err := opts.ResolveInstall(requests, []string{repo}, false); err == nil {
				t.Fatal("accepted invalid plan")
			}
			if records, err := state.ListInstalled(opts.DB); err != nil || len(records) > 0 {
				t.Fatalf("modified ledger: %v %v", records, err)
			}
			if _, err := os.Stat(filepath.Join(opts.Prefix, "bin", "shared")); !os.IsNotExist(err) {
				t.Fatalf("modified prefix: %v", err)
			}
		})
	}
}
func TestResolvedEmptyTargetRoot(t *testing.T) {
	opts := Options{Root: t.TempDir(), TargetPlatform: "linux-x86_64"}
	base := archiveWith(t, "libc", "1", "linux-x86_64", "loader", "binary", nil)
	app := archiveWith(t, "shell", "1", "linux-x86_64", "shell", "binary", needs("libc", "*"))
	if err := opts.ResolveInstall([]string{"shell"}, []string{catalogWith(t, app, base)}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(opts.Root, "bin", "shell")); err != nil {
		t.Fatal(err)
	}
}
func TestRollbackProtectsDependents(t *testing.T) {
	platform, _ := Platform()
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
	for _, v := range []string{"1", "2"} {
		archive := archiveWith(t, "base", v, platform, "base", v, nil)
		var err error
		if v == "1" {
			err = opts.Install(archive)
		} else {
			err = opts.Upgrade(archive)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := opts.Install(archiveWith(t, "app", "1", platform, "app", "app", needs("base", ">=2"))); err != nil {
		t.Fatal(err)
	}
	if err := opts.Rollback("base"); err == nil {
		t.Fatal("rollback broke dependent")
	}
}

func TestResolvedSignedArchive(t *testing.T) {
	platform, _ := Platform()
	repo := catalogWith(t, archiveWith(t, "signed", "1", platform, "signed", "signed", nil))
	archive := filepath.Join(repo, "0.adpm")
	key, err := sign.Generate("test")
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "key")
	public := filepath.Join(t.TempDir(), "key.pub")
	trust := t.TempDir()
	if err := sign.WritePrivate(private, key); err != nil {
		t.Fatal(err)
	}
	if err := sign.WritePublic(public, key); err != nil {
		t.Fatal(err)
	}
	if err := sign.Sign(archive, private, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := sign.InstallTrusted(public, trust); err != nil {
		t.Fatal(err)
	}
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir(), VerifyRequired: true, TrustDirs: []string{trust}}
	if err := opts.ResolveInstall([]string{"signed"}, []string{repo}, false); err != nil {
		t.Fatal(err)
	}
	record, err := state.ReadInstalled(opts.DB, "signed")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := fileSHA256(archive)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(archive)
	if err != nil {
		t.Fatal(err)
	}
	if record["archive_path"] != canonical || record["archive_sha256"] != sum {
		t.Fatalf("incorrect provenance: %v", record)
	}
}
