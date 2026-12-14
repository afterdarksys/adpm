package install

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
)

// Include rollback metadata and backup files in upgrade recovery, so a failed
// upgrade does not silently replace the previously available rollback snapshot.
func rollbackSnapshotPaths(db, name string, current map[string]any) ([]string, error) {
	dir := filepath.Join(db, "rollback", name)
	paths := []string{filepath.Join(dir, "record.json"), filepath.Join(dir, "manifest.json")}
	files, err := stringList(current["files"])
	if err != nil {
		return nil, err
	}
	for i := range files {
		paths = append(paths, filepath.Join(dir, "files", fmt.Sprint(i)))
	}
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			paths = append(paths, path)
		}
		return nil
	})
	return unique(paths), err
}

// Flush managed changes before committing or retiring a recovery journal.
func syncManaged(db, prefix string, paths []string) error {
	dirs := map[string]bool{}
	for _, path := range paths {
		base := prefix
		if rel, err := filepath.Rel(db, path); err == nil && !escapes(rel) {
			base = db
		}
		rel, err := inside(base, path)
		if err != nil || rel == "." {
			return fmt.Errorf("invalid durable target %s", path)
		}
		if _, err := safeJoin(base, rel); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err == nil && info.Mode().IsRegular() {
			f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			err = f.Sync()
			f.Close()
			if err != nil {
				return err
			}
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
		for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
			if info, err := os.Stat(parent); err == nil && info.IsDir() {
				dirs[parent] = true
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
			if parent == base || parent == filepath.Dir(parent) {
				break
			}
		}
	}
	ordered := []string{}
	for dir := range dirs {
		ordered = append(ordered, dir)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, dir := range ordered {
		if err := syncDirectory(dir); err != nil {
			return err
		}
	}
	return nil
}
