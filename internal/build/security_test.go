package build

import (
	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildWithoutHooks(t *testing.T) {
	opts := Options{Name: "hookfree", Version: "1.0", Output: t.TempDir(), Compress: "gzip", NoHooks: true, Binaries: []string{executable(t, "demo")}}
	result, err := Build(opts)
	if err != nil {
		t.Fatal(err)
	}
	tree := t.TempDir()
	if err := pkgarchive.ExtractAuto(result.Archive, tree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tree, "INSTALL.sh")); !os.IsNotExist(err) {
		t.Fatal("generated script in hook-free build")
	}
	opts.Preinstall = "explicit.sh"
	if _, err := Build(opts); err == nil {
		t.Fatal("silently accepted explicit hook")
	}
}
