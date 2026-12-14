package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"

	"github.com/afterdarksys/adpm/internal/permissions"
	"github.com/afterdarksys/adpm/internal/state"
)

type journal struct {
	Name        string         `json:"name"`
	Version     string         `json:"version"`
	Prefix      string         `json:"prefix"`
	Items       []snapshotItem `json:"items"`
	Directories []string       `json:"directories"`
}

func lockInstall(db string) (func(), error) {
	if err := os.MkdirAll(db, 0755); err != nil {
		return nil, err
	}
	if err := permissions.TrustedTree(db); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(db, ".install.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another install operation is active: %w", err)
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func checkPending(db string) error {
	_, err := os.Stat(filepath.Join(db, "transaction", "journal.json"))
	if err == nil {
		return fmt.Errorf("unfinished installation; run adpm install --recover with the same root/database")
	}
	if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func syncJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (o Options) transaction(db, prefix, name, version string, files []string, current map[string]any, apply func() error, extraPaths ...string) error {
	dir := filepath.Join(db, "transaction")
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0700); err != nil {
		return err
	}
	j := journal{Name: name, Version: version, Prefix: prefix}
	old, err := stringList(current["files"])
	if err != nil {
		return err
	}
	paths := append(append([]string{}, files...), old...)
	paths = append(paths, filepath.Join(db, "installed", name+".json"), filepath.Join(db, "owners.json"))
	paths = append(paths, extraPaths...)
	sort.Strings(paths)
	paths = unique(paths)
	dirs := map[string]bool{}
	for i, path := range paths {
		item := snapshotItem{Target: path}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			for parent := filepath.Dir(path); parent != prefix && parent != db && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
				if _, err := os.Lstat(parent); err == nil {
					break
				} else if !os.IsNotExist(err) {
					return err
				}
				dirs[parent] = true
			}
		} else if err != nil {
			return err
		} else if info.Mode()&os.ModeSymlink != 0 {
			uid, gid, _, err := permissions.IDs(info)
			if err != nil {
				return err
			}
			item.UID, item.GID = &uid, &gid
			item.Link, err = os.Readlink(path)
			if err != nil {
				return err
			}
		} else if info.Mode().IsRegular() {
			mode := uint32(info.Mode())
			uid, gid, _, err := permissions.IDs(info)
			if err != nil {
				return err
			}
			item.Mode, item.UID, item.GID = &mode, &uid, &gid
			item.Backup = filepath.Join(dir, "files", strconv.Itoa(i))
			if err := copyFile(path, item.Backup, 0600); err != nil {
				return err
			}
			f, err := os.Open(item.Backup)
			if err != nil {
				return err
			}
			err = f.Sync()
			f.Close()
			if err != nil {
				return err
			}
		} else {
			return fmt.Errorf("cannot transactionally replace non-file %s", path)
		}
		j.Items = append(j.Items, item)
	}
	for dir := range dirs {
		j.Directories = append(j.Directories, dir)
	}
	sort.Slice(j.Directories, func(i, k int) bool { return len(j.Directories[i]) > len(j.Directories[k]) })
	if err := syncDirectory(filepath.Join(dir, "files")); err != nil {
		return err
	}
	if err := syncJSON(filepath.Join(dir, "journal.json"), j); err != nil {
		return err
	}
	o.checkpointAt("journal")
	if err := apply(); err != nil {
		if restoreErr := restoreJournal(db, j); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("recovery incomplete; journal retained: %w", restoreErr))
		}
		return fmt.Errorf("%w (managed files and ledger restored; external hook effects are not reversible)", err)
	}
	if err := syncManaged(db, prefix, paths); err != nil {
		return fmt.Errorf("managed changes could not be flushed; recovery journal retained: %w", err)
	}
	if err := syncJSON(filepath.Join(dir, "committed.json"), true); err != nil {
		return fmt.Errorf("commit marker failed; recovery journal retained: %w", err)
	}
	o.checkpointAt("committed")
	return finishTransaction(db)
}

func restoreJournal(db string, j journal) error {
	for _, item := range j.Items {
		// Never traverse a parent symlink introduced by a failed hook.
		base := j.Prefix
		if rel, err := filepath.Rel(db, item.Target); err == nil && !escapes(rel) {
			base = db
		}
		rel, err := inside(base, item.Target)
		if err != nil || rel == "." {
			return fmt.Errorf("invalid recovery target %s", item.Target)
		}
		if _, err := safeJoin(base, rel); err != nil {
			return err
		}
		if err := restoreItem(item); err != nil {
			return err
		}
	}
	for _, dir := range j.Directories {
		_ = os.Remove(dir)
	} // Only empty directories.
	paths := make([]string, 0, len(j.Items))
	for _, item := range j.Items {
		paths = append(paths, item.Target)
	}
	if err := syncManaged(db, j.Prefix, paths); err != nil {
		return err
	}
	if _, err := state.AppendEvent(db, "recover", j.Name, j.Version, nil); err != nil {
		return err
	}
	return finishTransaction(db)
}

func (o Options) Recover() error {
	db, prefix, err := o.paths()
	if err != nil {
		return err
	}
	unlock, err := lockInstall(db)
	if err != nil {
		return err
	}
	defer unlock()
	dir := filepath.Join(db, "transaction")
	data, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "committed.json")); err == nil {
		return finishTransaction(db)
	} else if !os.IsNotExist(err) {
		return err
	}
	var j journal
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	if j.Prefix != prefix {
		return fmt.Errorf("recovery requires the original installation prefix")
	}
	if _, err := state.EnsureIdentity(j.Name, "package"); err != nil {
		return err
	}
	return restoreJournal(db, j)
}

// Retire the journal atomically before deleting backups. An interruption during
// cleanup must never leave a live journal referring to partially deleted data.
func finishTransaction(db string) error {
	done := filepath.Join(db, "transaction.done")
	if err := os.RemoveAll(done); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(db, "transaction"), done); err != nil {
		return err
	}
	if err := syncDirectory(db); err != nil {
		return err
	}
	return os.RemoveAll(done)
}

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
