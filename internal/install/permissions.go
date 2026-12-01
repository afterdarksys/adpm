package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/afterdarksys/adpm/internal/permissions"
	"github.com/afterdarksys/adpm/internal/state"
)

type permissionEntry struct {
	Kind   string `json:"kind"`
	Mode   uint32 `json:"mode"`
	UID    uint32 `json:"uid"`
	GID    uint32 `json:"gid"`
	SHA256 string `json:"sha256,omitempty"`
	Link   string `json:"link,omitempty"`
}

type permissionManifest struct {
	Version     int                        `json:"version"`
	Files       map[string]permissionEntry `json:"files"`
	Directories map[string]permissionEntry `json:"directories"`
}

// PermissionFinding is actionable audit output. Repaired findings remain in
// the report, but do not make the command fail.
type PermissionFinding struct {
	Package  string `json:"package"`
	Path     string `json:"path"`
	Problem  string `json:"problem"`
	Repaired bool   `json:"repaired"`
}

func digestFile(f *os.File) (string, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Validate every rollback entry before deleting the current installation.
func validateRollbackPermissions(prefix, snapshot string, record map[string]any, items []snapshotItem) error {
	files, err := stringList(record["files"])
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	for _, path := range files {
		allowed[path] = true
	}
	var baseline permissionManifest
	if record["permissions"] != nil {
		data, err := json.Marshal(record["permissions"])
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &baseline); err != nil {
			return err
		}
		if baseline.Version != 1 {
			return fmt.Errorf("invalid rollback permission baseline")
		}
	}
	for _, item := range items {
		if !allowed[item.Target] {
			return fmt.Errorf("unexpected rollback target %s", item.Target)
		}
		delete(allowed, item.Target)
		rel, err := inside(prefix, item.Target)
		if err != nil || rel == "." {
			return fmt.Errorf("rollback target outside prefix")
		}
		if _, err := safeJoin(prefix, rel); err != nil {
			return err
		}
		if item.Link != "" {
			if baseline.Version == 1 {
				expected, ok := baseline.Files[filepath.ToSlash(rel)]
				if !ok || expected.Kind != "symlink" || expected.Link != item.Link || item.UID == nil || item.GID == nil || *item.UID != expected.UID || *item.GID != expected.GID {
					return fmt.Errorf("rollback symlink differs from baseline")
				}
			}
			if filepath.IsAbs(item.Link) {
				return fmt.Errorf("absolute rollback symlink")
			}
			if _, err := inside(prefix, filepath.Join(filepath.Dir(item.Target), item.Link)); err != nil {
				return err
			}
			continue
		}
		backupRel, err := inside(snapshot, item.Backup)
		if err != nil || backupRel == "." {
			return fmt.Errorf("rollback backup outside snapshot")
		}
		f, err := permissions.OpenFile(snapshot, backupRel)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return err
		}
		mode := info.Mode()
		if item.Mode != nil {
			mode = os.FileMode(*item.Mode)
		}
		if err := permissions.Check(item.Target, mode); err != nil {
			f.Close()
			return err
		}
		if baseline.Version == 1 {
			expected, ok := baseline.Files[filepath.ToSlash(rel)]
			digest, err := digestFile(f)
			if err != nil || !ok || expected.Kind != "file" || digest != expected.SHA256 || uint32(mode.Perm()) != expected.Mode {
				f.Close()
				return fmt.Errorf("rollback backup differs from permission baseline: %s", item.Target)
			}
			if item.UID == nil || item.GID == nil || *item.UID != expected.UID || *item.GID != expected.GID {
				f.Close()
				return fmt.Errorf("rollback ownership differs from baseline")
			}
		}
		f.Close()
	}
	if baseline.Version == 1 && len(allowed) != 0 {
		return fmt.Errorf("incomplete rollback snapshot")
	}
	return nil
}

func capturePermissions(prefix string, files []string) (permissionManifest, error) {
	m := permissionManifest{Version: 1, Files: map[string]permissionEntry{}, Directories: map[string]permissionEntry{}}
	for _, path := range files {
		rel, err := inside(prefix, path)
		if err != nil || rel == "." {
			return m, fmt.Errorf("permission path outside prefix: %s", path)
		}
		if _, err := safeJoin(prefix, rel); err != nil {
			return m, err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return m, err
		}
		uid, gid, links, err := permissions.IDs(info)
		if err != nil {
			return m, err
		}
		e := permissionEntry{Mode: uint32(info.Mode().Perm()), UID: uid, GID: gid, Kind: "file"}
		if info.Mode()&os.ModeSymlink != 0 {
			e.Kind = "symlink"
			e.Link, err = os.Readlink(path)
			if err != nil {
				return m, err
			}
			if _, err := resolveInside(prefix, path); err != nil {
				return m, err
			}
		} else {
			if err := permissions.Check(path, info.Mode()); err != nil {
				return m, err
			}
			if !info.Mode().IsRegular() || links != 1 {
				return m, fmt.Errorf("unsafe type or hard link: %s", path)
			}
			f, err := permissions.OpenFile(prefix, rel)
			if err != nil {
				return m, err
			}
			e.SHA256, err = digestFile(f)
			f.Close()
			if err != nil {
				return m, err
			}
		}
		m.Files[filepath.ToSlash(rel)] = e
		for dir := filepath.Dir(rel); ; dir = filepath.Dir(dir) {
			path := filepath.Join(prefix, dir)
			info, err := os.Stat(path)
			if err != nil {
				return m, err
			}
			uid, gid, _, err := permissions.IDs(info)
			if err != nil {
				return m, err
			}
			m.Directories[filepath.ToSlash(dir)] = permissionEntry{Kind: "directory", Mode: uint32(info.Mode().Perm()), UID: uid, GID: gid}
			if dir == "." {
				break
			}
		}
	}
	return m, nil
}

// AuditPermissions compares installed files to their recorded baseline. Old
// installations are reported as unbaselined; observed files are never adopted.
// Repair uses the same open file descriptor for hashing, chown and chmod.
func (o Options) AuditPermissions(pkg string, repair bool) ([]PermissionFinding, error) {
	db, prefix, err := o.paths()
	if err != nil {
		return nil, err
	}
	unlock, err := lockInstall(db)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := checkPending(db); err != nil {
		return nil, err
	}
	if err := o.prepareTarget(db, prefix); err != nil {
		return nil, err
	}
	records, err := state.ListInstalled(db)
	if err != nil {
		return nil, err
	}
	findings := []PermissionFinding{}
	found := pkg == ""
	for _, record := range records {
		name, _ := record["name"].(string)
		if pkg != "" && name != pkg {
			continue
		}
		found = true
		base, ok := record["prefix"].(string)
		if !ok || !filepath.IsAbs(base) {
			return findings, fmt.Errorf("invalid recorded prefix for %s", name)
		}
		if o.Root != "" && base != prefix {
			return findings, fmt.Errorf("recorded prefix differs from target")
		}
		add := func(path, problem string) {
			findings = append(findings, PermissionFinding{Package: name, Path: path, Problem: problem})
		}
		if err := permissions.TrustedDir(base); err != nil {
			add(base, err.Error())
			continue
		}
		if record["permissions"] == nil {
			add(base, "missing permission baseline; reinstall from a trusted package")
			continue
		}
		data, err := json.Marshal(record["permissions"])
		if err != nil {
			return findings, err
		}
		var manifest permissionManifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			return findings, err
		}
		if manifest.Version != 1 || manifest.Files == nil {
			return findings, fmt.Errorf("invalid permission baseline for %s", name)
		}
		dirs := make([]string, 0, len(manifest.Directories))
		for dir := range manifest.Directories {
			dirs = append(dirs, dir)
		}
		sort.Strings(dirs)
		for _, dir := range dirs {
			expected := manifest.Directories[dir]
			if filepath.IsAbs(dir) || filepath.Clean(dir) != dir || escapes(dir) || expected.Kind != "directory" || expected.Mode > 0777 {
				return findings, fmt.Errorf("invalid directory baseline")
			}
			if err := permissions.CheckRaw(dir, uint64(expected.Mode), false); err != nil {
				return findings, err
			}
			var f *os.File
			if dir == "." {
				f, err = os.Open(base)
			} else {
				f, err = permissions.OpenFile(base, dir)
			}
			path := filepath.Join(base, dir)
			if err != nil {
				add(path, err.Error())
				continue
			}
			info, statErr := f.Stat()
			f.Close()
			if statErr != nil {
				add(path, statErr.Error())
				continue
			}
			uid, gid, _, idErr := permissions.IDs(info)
			if idErr != nil || !info.IsDir() || info.Mode().Perm() != os.FileMode(expected.Mode) || uid != expected.UID || gid != expected.GID || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
				add(path, "directory mode/owner drift; shared directories require manual review")
			}
		}
		files, err := stringList(record["files"])
		if err != nil {
			return findings, err
		}
		sort.Strings(files)
		if len(files) != len(manifest.Files) {
			return findings, fmt.Errorf("incomplete permission baseline for %s", name)
		}
		for _, path := range files {
			rel, err := inside(base, path)
			if err != nil || rel == "." {
				return findings, fmt.Errorf("recorded path outside prefix: %s", path)
			}
			expected, ok := manifest.Files[filepath.ToSlash(rel)]
			if !ok {
				return findings, fmt.Errorf("missing permission entry for %s", path)
			}
			owner, err := state.OwnerOf(db, path)
			if err != nil || owner.Package != name {
				add(path, "package ownership mismatch")
				continue
			}
			if _, err := safeJoin(base, rel); err != nil {
				add(path, err.Error())
				continue
			}
			if expected.Kind == "symlink" {
				info, err := os.Lstat(path)
				if err != nil {
					add(path, err.Error())
					continue
				}
				link, err := os.Readlink(path)
				uid, gid, _, idErr := permissions.IDs(info)
				if err != nil || idErr != nil || link != expected.Link || uid != expected.UID || gid != expected.GID {
					add(path, "symlink type, target, or ownership changed; reinstall required")
				}
				continue
			}
			if expected.Kind != "file" || expected.Mode > 0777 {
				return findings, fmt.Errorf("invalid permission baseline for %s", path)
			}
			if err := permissions.CheckRaw(path, uint64(expected.Mode), false); err != nil {
				return findings, err
			}
			hash, err := hex.DecodeString(expected.SHA256)
			if err != nil || len(hash) != 32 {
				return findings, fmt.Errorf("invalid baseline digest for %s", path)
			}
			finding := auditPermissionFile(base, rel, expected, repair)
			if finding != nil {
				finding.Package = name
				findings = append(findings, *finding)
				if finding.Repaired {
					if _, err := state.AppendEvent(db, "permissions-repair", name, fmt.Sprint(record["version"]), map[string]any{"path": path, "mode": expected.Mode, "uid": expected.UID, "gid": expected.GID}); err != nil {
						return findings, err
					}
				}
			}
		}
	}
	if !found {
		return findings, fmt.Errorf("package is not installed: %s", pkg)
	}
	return findings, nil
}

func auditPermissionFile(base, rel string, expected permissionEntry, repair bool) *PermissionFinding {
	r := &PermissionFinding{Path: filepath.Join(base, rel)}
	f, err := permissions.OpenFile(base, rel)
	if err != nil {
		r.Problem = err.Error()
		return r
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		r.Problem = err.Error()
		return r
	}
	uid, gid, links, err := permissions.IDs(info)
	if err != nil || !info.Mode().IsRegular() || links != 1 {
		r.Problem = "unsafe file type or hard link; reinstall required"
		return r
	}
	digest, err := digestFile(f)
	if err != nil {
		r.Problem = err.Error()
		return r
	}
	if digest != expected.SHA256 {
		r.Problem = "file content changed; permission repair refused, restore from a trusted package"
		return r
	}
	if info.Mode().Perm() == os.FileMode(expected.Mode) && info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0 && uid == expected.UID && gid == expected.GID {
		return nil
	}
	r.Problem = fmt.Sprintf("mode/owner drift: have %s %d:%d, want %04o %d:%d", info.Mode(), uid, gid, expected.Mode, expected.UID, expected.GID)
	if !repair {
		return r
	}
	if uid != expected.UID || gid != expected.GID {
		err = f.Chown(int(expected.UID), int(expected.GID))
	}
	if err == nil {
		err = f.Chmod(os.FileMode(expected.Mode))
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		r.Problem += "; repair failed: " + err.Error()
		return r
	}
	r.Repaired = true
	return r
}
