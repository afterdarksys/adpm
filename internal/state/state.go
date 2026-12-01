// Package state is the ADPM install and build ledger.
//
// Threats: cross-package file ownership takeover and torn ledger writes.
// It does not authenticate package bytes or hide the database from the local user.
package state

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

const SchemaVersion = 1

var identityPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+:-]*$`)

// OwnershipConflict means a path is already claimed by another package.
type OwnershipConflict struct {
	Path    string
	Package string
	Version string
}

func (e *OwnershipConflict) Error() string {
	return strings.TrimSpace(fmt.Sprintf("%s is owned by %s %s", e.Path, e.Package, e.Version))
}

// DatabasePath resolves the ledger directory. An explicit value wins, then
// ADPM_DB, then ~/.local/share/adpm.
func DatabasePath(explicit string) (string, error) {
	if explicit != "" {
		return expandHome(explicit)
	}
	if value := os.Getenv("ADPM_DB"); value != "" {
		return expandHome(value)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve ADPM database: %w", err)
	}
	return filepath.Join(home, ".local", "share", "adpm"), nil
}

// PrefixPath resolves the install prefix. ADPM_PREFIX wins, then ~/.local.
func PrefixPath() (string, error) {
	if value := os.Getenv("ADPM_PREFIX"); value != "" {
		return expandHome(value)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve install prefix: %w", err)
	}
	return filepath.Join(home, ".local"), nil
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand %s: %w", path, err)
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~/")), nil
	}
	return path, nil
}

// EnsureIdentity rejects names that could escape the ledger directory.
func EnsureIdentity(value, label string) (string, error) {
	if !identityPattern.MatchString(value) {
		return "", fmt.Errorf("invalid %s: %q", label, value)
	}
	return value, nil
}

func utcNow() string {
	return time.Now().UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z")
}

func withLock(db string, fn func() error) error {
	if err := os.MkdirAll(db, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(db, ".state.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock state database: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn()
}

func atomicWriteJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(encoded); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func newEventID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("event id: %w", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}

// AppendEvent adds one append-only history line.
func AppendEvent(db, action, pkg, version string, details map[string]any) (map[string]any, error) {
	if _, err := EnsureIdentity(action, "action"); err != nil {
		return nil, err
	}
	if _, err := EnsureIdentity(pkg, "package"); err != nil {
		return nil, err
	}
	id, err := newEventID()
	if err != nil {
		return nil, err
	}
	event := map[string]any{
		"schema_version": SchemaVersion,
		"event_id":       id,
		"timestamp":      utcNow(),
		"action":         action,
		"package":        pkg,
		"version":        version,
	}
	for key, value := range details {
		event[key] = value
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(db, 0o755); err != nil {
		return nil, err
	}
	history, err := os.OpenFile(filepath.Join(db, "history.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer history.Close()
	if err := syscall.Flock(int(history.Fd()), syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("lock history: %w", err)
	}
	defer syscall.Flock(int(history.Fd()), syscall.LOCK_UN)
	if _, err := history.Write(append(encoded, '\n')); err != nil {
		return nil, err
	}
	if err := history.Sync(); err != nil {
		return nil, err
	}
	return event, nil
}

// ReadHistory returns the append-only ledger, optionally filtered by package.
func ReadHistory(db, pkg string) ([]map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(db, "history.jsonl"))
	if os.IsNotExist(err) {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var events []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, fmt.Errorf("history: %w", err)
		}
		if pkg == "" || event["package"] == pkg {
			events = append(events, event)
		}
	}
	if events == nil {
		events = []map[string]any{}
	}
	return events, nil
}

type ownerFile struct {
	Package string `json:"package"`
	Version string `json:"version"`
}

type ownersDocument struct {
	SchemaVersion int                  `json:"schema_version"`
	Files         map[string]ownerFile `json:"files"`
}

func readOwners(db string) (ownersDocument, error) {
	path := filepath.Join(db, "owners.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ownersDocument{SchemaVersion: SchemaVersion, Files: map[string]ownerFile{}}, nil
	}
	if err != nil {
		return ownersDocument{}, err
	}
	var doc ownersDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return ownersDocument{}, fmt.Errorf("owners.json: %w", err)
	}
	if doc.SchemaVersion == 0 {
		doc.SchemaVersion = SchemaVersion
	}
	if doc.Files == nil {
		doc.Files = map[string]ownerFile{}
	}
	return doc, nil
}

// Owner is the installed package that claims one path.
type Owner struct {
	Path    string
	Package string
	Version string
}

// NotOwnedError means the ledger has no package for this path.
type NotOwnedError struct {
	Path string
}

func (e *NotOwnedError) Error() string {
	return fmt.Sprintf("file %s is not owned by any package", e.Path)
}

// OwnerOf reports the package that owns path. A relative path is resolved
// from the working directory. The recorded path is tried first so a packaged
// symlink is not replaced by its target. If that misses, the resolved target
// is tried.
func OwnerOf(db, path string) (Owner, error) {
	if path == "" {
		return Owner{}, fmt.Errorf("file path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Owner{}, err
	}
	abs = filepath.Clean(abs)
	doc, err := readOwners(db)
	if err != nil {
		return Owner{}, err
	}
	if owner, ok, err := lookupOwner(doc, abs); ok || err != nil {
		return owner, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		if owner, ok, err := lookupOwner(doc, resolved); ok || err != nil {
			return owner, err
		}
	}
	return Owner{}, &NotOwnedError{Path: abs}
}

// lookupOwner resolves only parent directories: owning a symlink does not
// imply ownership of its target, and directory aliases must preserve the leaf.
func lookupOwner(doc ownersDocument, path string) (Owner, bool, error) {
	if owner, ok := doc.Files[path]; ok {
		result, err := ownerResult(path, owner)
		return result, true, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return Owner{}, false, nil
	}
	canonical := filepath.Join(parent, filepath.Base(path))
	var found Owner
	var foundSet bool
	for recorded, owner := range doc.Files {
		recordedParent, err := filepath.EvalSymlinks(filepath.Dir(recorded))
		if err != nil || filepath.Join(recordedParent, filepath.Base(recorded)) != canonical {
			continue
		}
		match, err := ownerResult(recorded, owner)
		if err != nil {
			return Owner{}, false, err
		}
		if foundSet && found.Path != match.Path {
			return Owner{}, false, fmt.Errorf("%s matches more than one owned file", path)
		}
		found = match
		foundSet = true
	}
	return found, foundSet, nil
}

func ownerResult(path string, owner ownerFile) (Owner, error) {
	if owner.Package == "" || owner.Version == "" {
		return Owner{}, fmt.Errorf("%s has an incomplete ownership record", path)
	}
	return Owner{Path: path, Package: owner.Package, Version: owner.Version}, nil
}

// ReadOwners returns the file ownership map.
func ReadOwners(db string) (map[string]any, error) {
	doc, err := readOwners(db)
	if err != nil {
		return nil, err
	}
	files := map[string]any{}
	for path, owner := range doc.Files {
		files[path] = map[string]any{"package": owner.Package, "version": owner.Version}
	}
	return map[string]any{"schema_version": doc.SchemaVersion, "files": files}, nil
}

// ReadInstalled loads one installed record. A missing package returns nil, nil.
// Records written before schema and provenance fields remain readable.
func ReadInstalled(db, pkg string) (map[string]any, error) {
	if _, err := EnsureIdentity(pkg, "package"); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(db, "installed", pkg+".json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("installed %s: %w", pkg, err)
	}
	return record, nil
}

// ListInstalled returns every current install record, sorted by package name.
func ListInstalled(db string) ([]map[string]any, error) {
	dir := filepath.Join(db, "installed")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, strings.TrimSuffix(entry.Name(), ".json"))
		}
	}
	sort.Strings(names)
	records := make([]map[string]any, 0, len(names))
	for _, name := range names {
		record, err := ReadInstalled(db, name)
		if err != nil {
			return nil, err
		}
		if record != nil {
			records = append(records, record)
		}
	}
	return records, nil
}

// CheckOwnership rejects paths owned by a different package.
func CheckOwnership(db, pkg string, files []string) error {
	if _, err := EnsureIdentity(pkg, "package"); err != nil {
		return err
	}
	doc, err := readOwners(db)
	if err != nil {
		return err
	}
	seen := map[string]struct{}{}
	ordered := append([]string(nil), files...)
	sort.Strings(ordered)
	for _, path := range ordered {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		owner, ok := doc.Files[path]
		if ok && owner.Package != pkg {
			return &OwnershipConflict{Path: path, Package: owner.Package, Version: owner.Version}
		}
	}
	return nil
}

func fileList(value any) ([]string, error) {
	switch typed := value.(type) {
	case nil:
		return []string{}, nil
	case []string:
		return append([]string(nil), typed...), nil
	case []any:
		files := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("file list contains a non-string")
			}
			files = append(files, text)
		}
		return files, nil
	default:
		return nil, fmt.Errorf("file list has unexpected type %T", value)
	}
}

func uniqueSorted(files []string) []string {
	seen := map[string]struct{}{}
	for _, file := range files {
		seen[file] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for file := range seen {
		out = append(out, file)
	}
	sort.Strings(out)
	return out
}

// RecordInstall claims ownership and writes the current install record.
func RecordInstall(db string, record map[string]any, action string, details map[string]any) (map[string]any, error) {
	name, _ := record["name"].(string)
	pkg, err := EnsureIdentity(name, "package")
	if err != nil {
		return nil, err
	}
	version, err := EnsureIdentity(fmt.Sprint(record["version"]), "version")
	if err != nil {
		return nil, err
	}
	files, err := fileList(record["files"])
	if err != nil {
		return nil, err
	}
	files = uniqueSorted(files)
	stored := map[string]any{}
	for key, value := range record {
		stored[key] = value
	}
	stored["schema_version"] = SchemaVersion
	stored["name"] = pkg
	stored["version"] = version
	stored["files"] = files
	if action == "" {
		action = "install"
	}
	err = withLock(db, func() error {
		if err := CheckOwnership(db, pkg, files); err != nil {
			return err
		}
		doc, err := readOwners(db)
		if err != nil {
			return err
		}
		fileSet := map[string]struct{}{}
		for _, file := range files {
			fileSet[file] = struct{}{}
		}
		for path, owner := range doc.Files {
			if owner.Package == pkg {
				if _, keep := fileSet[path]; !keep {
					delete(doc.Files, path)
				}
			}
		}
		for _, path := range files {
			doc.Files[path] = ownerFile{Package: pkg, Version: version}
		}
		doc.SchemaVersion = SchemaVersion
		if err := atomicWriteJSON(filepath.Join(db, "owners.json"), doc); err != nil {
			return err
		}
		if err := atomicWriteJSON(filepath.Join(db, "installed", pkg+".json"), stored); err != nil {
			return err
		}
		_, err = AppendEvent(db, action, pkg, version, details)
		return err
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// RecordRemove drops the current install record and releases its files.
// History is preserved.
func RecordRemove(db, pkg string, details map[string]any) (map[string]any, error) {
	if _, err := EnsureIdentity(pkg, "package"); err != nil {
		return nil, err
	}
	var removed map[string]any
	err := withLock(db, func() error {
		record, err := ReadInstalled(db, pkg)
		if err != nil {
			return err
		}
		if record == nil {
			return fmt.Errorf("package is not installed: %s", pkg)
		}
		doc, err := readOwners(db)
		if err != nil {
			return err
		}
		for path, owner := range doc.Files {
			if owner.Package == pkg {
				delete(doc.Files, path)
			}
		}
		if err := atomicWriteJSON(filepath.Join(db, "owners.json"), doc); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(db, "installed", pkg+".json")); err != nil {
			return err
		}
		version, _ := record["version"].(string)
		if _, err := AppendEvent(db, "remove", pkg, version, details); err != nil {
			return err
		}
		removed = record
		return nil
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

var checksumPattern = regexp.MustCompile(`^[0-9a-fA-F]{3,64}$`)

// RecordBuild stores one build record keyed by its archive checksum.
func RecordBuild(db string, record map[string]any) (string, error) {
	name, _ := record["name"].(string)
	pkg, err := EnsureIdentity(name, "package")
	if err != nil {
		return "", err
	}
	version, err := EnsureIdentity(fmt.Sprint(record["version"]), "version")
	if err != nil {
		return "", err
	}
	checksum := fmt.Sprint(record["sha256"])
	if !checksumPattern.MatchString(checksum) {
		return "", fmt.Errorf("build record requires a hexadecimal SHA-256")
	}
	stored := map[string]any{}
	for key, value := range record {
		stored[key] = value
	}
	stored["schema_version"] = SchemaVersion
	stored["name"] = pkg
	stored["version"] = version
	path := filepath.Join(db, "builds", pkg, version, checksum+".json")
	err = withLock(db, func() error {
		if err := atomicWriteJSON(path, stored); err != nil {
			return err
		}
		archive, _ := stored["archive_path"].(string)
		_, err := AppendEvent(db, "build", pkg, version, map[string]any{
			"sha256":       checksum,
			"archive_path": archive,
		})
		return err
	})
	if err != nil {
		return "", err
	}
	return path, nil
}
