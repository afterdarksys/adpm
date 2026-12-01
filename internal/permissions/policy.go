// Package permissions implements ADPM's strict portable permission policy.
package permissions

import (
	"fmt"
	"os"
)

// CheckRaw checks Unix mode bits before extraction or umask can hide them.
// Privileged modes and shared writable payloads require a future explicit policy.
func CheckRaw(name string, mode uint64, symlink bool) error {
	if mode & ^uint64(0177777) != 0 {
		return fmt.Errorf("invalid permission mode on %s: %o", name, mode)
	}
	if symlink {
		return nil
	}
	if mode&07000 != 0 {
		return fmt.Errorf("unsafe permissions on %s: special mode bits %04o are unsupported", name, mode&07777)
	}
	if mode&0022 != 0 {
		return fmt.Errorf("unsafe permissions on %s: group/other writable mode %04o", name, mode&07777)
	}
	return nil
}

func Check(name string, mode os.FileMode) error {
	if mode&os.ModeSymlink != 0 {
		return nil
	}
	if !mode.IsRegular() && !mode.IsDir() {
		return fmt.Errorf("unsupported file type on %s", name)
	}
	if mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return fmt.Errorf("unsafe permissions on %s: special mode bits", name)
	}
	return CheckRaw(name, uint64(mode.Perm()), false)
}
