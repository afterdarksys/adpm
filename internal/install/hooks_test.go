package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/build"
	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/state"
)

func hookArchive(t *testing.T, version, pre, post string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	opts := build.Options{Name: "hooks", Version: version, Output: dir, Compress: "gzip", Binaries: []string{write("app", version)}}
	if pre != "" {
		opts.Preinstall = write("pre", pre)
	}
	if post != "" {
		opts.Postinstall = write("post", post)
	}
	result, err := build.Build(opts)
	if err != nil {
		t.Fatal(err)
	}
	return result.Archive
}

func TestHookOrderContextAndUpgrade(t *testing.T) {
	var output bytes.Buffer
	opts := Options{DB: t.TempDir(), Prefix: t.TempDir(), Stdout: &output, Stderr: &output}
	t.Setenv("ADPM_PREFIX", "/incorrect-inherited-prefix")
	for _, version := range []string{"1", "2"} {
		pre := `set -eu
[ "$PWD" -ef "$ADPM_PACKAGE_ROOT" ]
[ "$ADPM_PACKAGE_NAME" = hooks ]
[ "$PACKAGE_VERSION" = "$ADPM_PACKAGE_VERSION" ]
[ -d "$ADPM_DB" ]
[ -n "$ADPM_PLATFORM" ]
[ "$ADPM_HOOK" = preinstall ]
if [ "$ADPM_ACTION" = install ]; then
 [ ! -e "$ADPM_PREFIX/bin/app" ]
else
 [ "$(cat "$ADPM_PREFIX/bin/app")" = 1 ]
fi
printf 'pre:%s\n' "$ADPM_ACTION"
`
		post := `set -eu
[ "$ADPM_HOOK" = postinstall ]
[ "$(cat "$ADPM_PREFIX/bin/app")" = "$ADPM_PACKAGE_VERSION" ]
printf 'post:%s\n' "$ADPM_ACTION"
`
		archive := hookArchive(t, version, pre, post)
		var err error
		if version == "1" {
			err = opts.Install(archive)
		} else {
			err = opts.Upgrade(archive)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, action := range []string{"install", "upgrade"} {
		pre, post := strings.Index(output.String(), "pre:"+action), strings.Index(output.String(), "post:"+action)
		if pre < 0 || post <= pre {
			t.Fatalf("unexpected order: %s", &output)
		}
	}
}

func TestHookFailures(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		for _, phase := range []string{"pre", "post"} {
			t.Run(phase+map[bool]string{false: "Install", true: "Upgrade"}[upgrade], func(t *testing.T) {
				opts := Options{DB: t.TempDir(), Prefix: t.TempDir()}
				if upgrade {
					if err := opts.Install(hookArchive(t, "1", "", "")); err != nil {
						t.Fatal(err)
					}
				}
				pre, post := "", ""
				if phase == "pre" {
					pre = "exit 42"
				} else {
					post = "exit 42"
				}
				archive := hookArchive(t, "2", pre, post)
				var err error
				if upgrade {
					err = opts.Upgrade(archive)
				} else {
					err = opts.Install(archive)
				}
				if err == nil || !strings.Contains(err.Error(), "exit status 42") {
					t.Fatalf("error = %v", err)
				}
				record, err := state.ReadInstalled(opts.DB, "hooks")
				if err != nil {
					t.Fatal(err)
				}
				contents, readErr := os.ReadFile(filepath.Join(opts.Prefix, "bin", "app"))
				if upgrade {
					if record == nil || record["version"] != "1" || string(contents) != "1" {
						t.Fatalf("old install changed: %v, %s", record, contents)
					}
				} else {
					if record != nil {
						t.Fatalf("failed install recorded success: %v", record)
					}
					if !os.IsNotExist(readErr) {
						t.Fatal("pre failure copied payload")
					}

				}
			})
		}
	}
}

func TestLegacyHookFallbackAndExplicitPrecedence(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		archive := hookArchive(t, "1", "", "")
		root := t.TempDir()
		if err := pkgarchive.ExtractAuto(archive, root); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "INSTALL.sh"), []byte("echo legacy"), 0600); err != nil {
			t.Fatal(err)
		}
		if explicit {
			if err := os.WriteFile(filepath.Join(root, "POSTINSTALL.sh"), []byte("echo explicit"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := pkgarchive.WriteCPIO(root, archive, "gzip"); err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		opts := Options{DB: t.TempDir(), Prefix: t.TempDir(), Stdout: &output}
		if err := opts.Install(archive); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(output.String(), "legacy") == explicit {
			t.Fatalf("wrong fallback: %s", &output)
		}
		if explicit && !strings.Contains(output.String(), "explicit") {
			t.Fatal("missing explicit hook")
		}
	}
}

func TestNonRegularHookRejectedBeforePreinstall(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink("PREINSTALL.sh", filepath.Join(root, "POSTINSTALL.sh")); err != nil {
		t.Fatal(err)
	}
	if err := (Options{}).validateHooks(root); err == nil {
		t.Fatal("accepted symlink hook")
	}
}
