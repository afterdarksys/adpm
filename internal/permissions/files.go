package permissions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func IDs(info os.FileInfo) (uint32, uint32, uint64, error) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, 0, fmt.Errorf("Unix ownership information unavailable")
	}
	return s.Uid, s.Gid, uint64(s.Nlink), nil
}

// TrustedDir checks the anchor and its ancestors. Sticky system temporary
// directories are allowed above the anchor, never at the anchor itself.
func TrustedDir(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	for p := resolved; ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		uid, _, _, err := IDs(info)
		if err != nil {
			return err
		}
		if !info.IsDir() || (uid != 0 && uid != uint32(os.Geteuid())) {
			return fmt.Errorf("untrusted directory owner/type: %s", p)
		}
		if p == resolved && info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return fmt.Errorf("unsupported special directory permissions: %s", p)
		}
		if info.Mode().Perm()&0022 != 0 && !(p != resolved && info.Mode()&os.ModeSticky != 0) {
			return fmt.Errorf("unsafe writable directory: %s", p)
		}
		d, err := os.Open(p)
		if err != nil {
			return err
		}
		err = CheckExtendedFD(int(d.Fd()))
		d.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return nil
}

// OpenFile pins every directory using openat and refuses symlink traversal.
// The explicit anchor may use OS aliases (e.g. /var on macOS).
func OpenFile(base, rel string) (*os.File, error) {
	if filepath.IsAbs(rel) || rel == "." || filepath.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, fmt.Errorf("unsafe relative path %q", rel)
	}
	if err := TrustedDir(base); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(canonical, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if e != nil {
			return nil, fmt.Errorf("open %s: %w", rel, e)
		}
		fd = next
		if e := CheckExtendedFD(fd); e != nil {
			unix.Close(fd)
			return nil, e
		}
		if i < len(parts)-1 {
			var st unix.Stat_t
			if e = unix.Fstat(fd, &st); e != nil {
				unix.Close(fd)
				return nil, e
			}
			if st.Mode&0022 != 0 || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
				unix.Close(fd)
				return nil, fmt.Errorf("unsafe parent directory of %s", rel)
			}
		}
	}
	return os.NewFile(uintptr(fd), filepath.Join(base, rel)), nil
}

// TrustedTree protects the ledger used as the authority for repairs.
func TrustedTree(base string) error {
	if err := TrustedDir(base); err != nil {
		return err
	}
	return filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() && filepath.Dir(path) == filepath.Clean(base) && strings.HasPrefix(info.Name(), "adpm-stage-") {
			return filepath.SkipDir
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in trusted database: %s", path)
		}
		if err := Check(path, info.Mode()); err != nil {
			return err
		}
		uid, _, links, err := IDs(info)
		if err != nil {
			return err
		}
		if uid != uint32(os.Geteuid()) && uid != 0 {
			return fmt.Errorf("untrusted database owner: %s", path)
		}
		if info.Mode().IsRegular() || info.IsDir() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			err = CheckExtendedFD(int(f.Fd()))
			f.Close()
			if err != nil {
				return err
			}
		}
		if info.Mode().IsRegular() && links != 1 {
			return fmt.Errorf("hard-linked database file: %s", path)
		}
		return nil
	})
}
