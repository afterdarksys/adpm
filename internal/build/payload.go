package build

import (
	"fmt"
	"github.com/afterdarksys/adpm/internal/permissions"
	"os"
	"path/filepath"
)

func copyPayloadTree(source, dest string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("payload must be a directory")
	}
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if err := permissions.Check(path, info.Mode()); err != nil {
			return err
		}
		out := filepath.Join(dest, rel)
		if info.IsDir() {
			return os.MkdirAll(out, info.Mode().Perm())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(target) {
				return fmt.Errorf("payload symlinks must be relative: %s", path)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(rel), target))
			if resolved == ".." || len(resolved) > 3 && resolved[:3] == "../" {
				return fmt.Errorf("payload symlink escapes root: %s", path)
			}
			return os.Symlink(target, out)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported payload file: %s", path)
		}
		return CopyPayload(path, out)
	})
}
