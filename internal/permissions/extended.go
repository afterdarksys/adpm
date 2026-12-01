package permissions

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// CheckExtendedFD refuses Linux POSIX ACLs and file capabilities instead of
// claiming that chmod alone establishes access policy. Other xattrs are data.
func CheckExtendedFD(fd int) error {
	n, err := unix.Flistxattr(fd, nil)
	if errors.Is(err, unix.ENOTSUP) {
		return nil
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	buf := make([]byte, n)
	n, err = unix.Flistxattr(fd, buf)
	if err != nil {
		return err
	}
	for _, name := range strings.Split(string(buf[:n]), "\x00") {
		if strings.HasPrefix(name, "system.posix_acl_") || name == "security.capability" {
			return fmt.Errorf("unsupported extended permissions: %s; manual review required", name)
		}
	}
	return nil
}
