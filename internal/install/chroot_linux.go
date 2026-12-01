//go:build linux

package install

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func checkChroot() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("--chroot requires root")
	}
	return nil
}
func configureChroot(cmd *exec.Cmd, root string) error {
	if err := checkChroot(); err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: root}
	return nil
}
