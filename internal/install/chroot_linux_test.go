//go:build linux

package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestChrootHelper(t *testing.T) {
	if os.Getenv("ADPM_CHROOT_HELPER") != "1" {
		return
	}
	if err := os.WriteFile("/proof", []byte("inside"), 0600); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestLinuxChrootExecution(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root; run Linux tests in a disposable container")
	}
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(exe, filepath.Join(root, "helper"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/helper", "-test.run=^TestChrootHelper$")
	cmd.Dir = "/"
	cmd.Env = []string{"ADPM_CHROOT_HELPER=1"}
	if err := configureChroot(cmd, root); err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("chroot helper (build tests with CGO_ENABLED=0): %s %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(root, "proof")); err != nil {
		t.Fatal(err)
	}
}
