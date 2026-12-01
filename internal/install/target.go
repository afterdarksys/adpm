package install

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (o Options) rootPaths() (string, string, error) {
	switch o.TargetPlatform {
	case "", "linux-x86_64", "linux-aarch64", "darwin-x86_64", "darwin-arm64":
	default:
		return "", "", fmt.Errorf("unsupported target platform %q", o.TargetPlatform)
	}
	if o.Chroot {
		if err := checkChroot(); err != nil {
			return "", "", err
		}
	}
	if o.System || o.Prefix != "" || o.DB != "" {
		return "", "", fmt.Errorf("--root cannot be combined with system, prefix, or database overrides")
	}
	root, err := filepath.Abs(o.Root)
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}

	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("target root must be an existing directory")
	}
	db, err := safeJoin(root, "var/lib/adpm/.probe")
	if err != nil {
		return "", "", err
	}
	return filepath.Dir(db), root, nil
}

func (o Options) mapPayload(rel string) (string, error) {
	if o.Root == "" {
		return mapPayload(rel)
	}
	rel = filepath.Clean(rel)
	if filepath.IsAbs(rel) || escapes(rel) || rel == "." {
		return "", fmt.Errorf("unsafe target payload path %q", rel)
	}
	if rel == "var/lib/adpm" || strings.HasPrefix(rel, "var/lib/adpm/") {
		return "", fmt.Errorf("payload cannot overwrite ADPM state")
	}
	return rel, nil
}

// Records are scoped to the selected target. Refuse stale records from another
// mount location instead of modifying the old host paths.
func (o Options) validateTargetRecord(prefix string, record map[string]any) error {
	if o.Root == "" || record == nil {
		return nil
	}
	files, err := stringList(record["files"])
	if err != nil {
		return err
	}
	for _, path := range files {
		rel, err := inside(prefix, path)
		if err != nil || rel == "." {
			return fmt.Errorf("record path is outside target root: %s", path)
		}
		if _, err := safeJoin(prefix, rel); err != nil {
			return err
		}
	}
	return nil
}

// A clean OS tree may be moved or booted. Rebase only the known ledger path
// fields, never arbitrary package metadata. The marker is written last so a
// partially completed rebase is retryable.
func (o Options) prepareTarget(db, root string) error {
	if o.Root == "" {
		return nil
	}
	marker := filepath.Join(db, "target-root.json")
	var previous string
	data, err := os.ReadFile(marker)
	if err == nil {
		if err := json.Unmarshal(data, &previous); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if previous == root {
		return nil
	}
	if err := checkPending(db); err != nil {
		return fmt.Errorf("recover unfinished installation before moving target root: %w", err)
	}
	if previous != "" {
		relocate := func(path string) (string, error) {
			if previous != "/" {
				if rel, e := inside(previous, path); e == nil {
					return filepath.Join(root, rel), nil
				}
			}
			if root != "/" {
				if rel, e := inside(root, path); e == nil && !escapes(rel) {
					return path, nil
				}
			}
			if previous == "/" {
				rel, e := inside(previous, path)
				if e != nil {
					return "", e
				}
				return filepath.Join(root, rel), nil
			}
			if root == "/" && filepath.IsAbs(path) {
				return path, nil
			}
			return "", fmt.Errorf("ledger path outside target: %s", path)
		}
		records, err := filepath.Glob(filepath.Join(db, "installed", "*.json"))
		if err != nil {
			return err
		}
		snapshots, err := filepath.Glob(filepath.Join(db, "rollback", "*", "record.json"))
		if err != nil {
			return err
		}
		for _, path := range append(records, snapshots...) {
			var record map[string]any
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			if e = json.Unmarshal(b, &record); e != nil {
				return e
			}
			files, e := stringList(record["files"])
			if e != nil {
				return e
			}
			for i, p := range files {
				files[i], e = relocate(p)
				if e != nil {
					return e
				}
			}
			record["files"] = files
			record["prefix"] = root
			if e := syncJSON(path, record); e != nil {
				return e
			}
		}
		ownersPath := filepath.Join(db, "owners.json")
		b, e := os.ReadFile(ownersPath)
		if e == nil {
			var doc map[string]any
			if e = json.Unmarshal(b, &doc); e != nil {
				return e
			}
			files, _ := doc["files"].(map[string]any)
			moved := map[string]any{}
			for p, v := range files {
				dest, e := relocate(p)
				if e != nil {
					return e
				}
				moved[dest] = v
			}
			doc["files"] = moved
			if e := syncJSON(ownersPath, doc); e != nil {
				return e
			}
		} else if !os.IsNotExist(e) {
			return e
		}
		manifests, e := filepath.Glob(filepath.Join(db, "rollback", "*", "manifest.json"))
		if e != nil {
			return e
		}
		for _, path := range manifests {
			var items []snapshotItem
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			if e = json.Unmarshal(b, &items); e != nil {
				return e
			}
			for i := range items {
				items[i].Target, e = relocate(items[i].Target)
				if e != nil {
					return e
				}
				if items[i].Backup != "" {
					items[i].Backup, e = relocate(items[i].Backup)
					if e != nil {
						return e
					}
				}
			}
			if e := syncJSON(path, items); e != nil {
				return e
			}
		}
	}
	return syncJSON(marker, root)
}
