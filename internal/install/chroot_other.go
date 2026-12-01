//go:build !linux

package install

import (
	"fmt"
	"os/exec"
)

func checkChroot() error                          { return fmt.Errorf("--chroot is supported only on Linux") }
func configureChroot(_ *exec.Cmd, _ string) error { return checkChroot() }
