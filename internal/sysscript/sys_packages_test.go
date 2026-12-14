package sysscript

import (
	"os"
	"path/filepath"
	"testing"

	"go.starlark.net/starlark"
)

func TestPacmanPackageBuiltins(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "args")
	script := `#!/bin/sh
case "$1" in
  -Q) printf 'fixture 2:1.0-1\n' ;;
  -Ss) printf 'extra/fixture 2:1.0-1 [installed]\n    Fixture description\n' ;;
  *) printf '%s\n' "$@" > "$ADPM_TEST_PACMAN_ARGS" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "pacman"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "checkupdates"), []byte("#!/bin/sh\nexit 2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("ADPM_TEST_PACMAN_ARGS", log)
	engine := New(&Entitlements{AllowExec: true})
	if got := detectPkgBackend().name; got != "pacman" {
		t.Fatal(got)
	}
	value, err := engine.packagesList(nil, nil, nil, nil)
	if err != nil || value.(*starlark.List).Len() != 1 {
		t.Fatalf("list: %v %v", value, err)
	}
	value, err = engine.packagesSearch(nil, nil, starlark.Tuple{starlark.String("fixture")}, nil)
	if err != nil || value.(*starlark.List).Len() != 1 {
		t.Fatalf("search: %v %v", value, err)
	}
	row := value.(*starlark.List).Index(0).(*starlark.Dict)
	description, _, _ := row.Get(starlark.String("description"))
	if description != starlark.String("Fixture description") {
		t.Fatal(description)
	}
	value, err = engine.packagesUpdate(nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	success, _, _ := value.(*starlark.Dict).Get(starlark.String("success"))
	if success != starlark.True {
		t.Fatal("no updates treated as error", value)
	}
	value, err = engine.packagesUpgrade(nil, nil, starlark.Tuple{starlark.String("fixture")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	success, _, _ = value.(*starlark.Dict).Get(starlark.String("success"))
	if success != starlark.False {
		t.Fatal("accepted partial upgrade", value)
	}
	if _, err := engine.packagesUpgrade(nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(log)
	if err != nil || string(args) != "-Syu\n--noconfirm\n" {
		t.Fatalf("upgrade arguments: %q %v", args, err)
	}
}
