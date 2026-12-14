// Package pacmansync observes pacman's local ALPM database and backup files.
package pacmansync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/afterdarksys/adpm/internal/archpkg"
	"github.com/afterdarksys/adpm/internal/nativesync"
)

type Package = nativesync.Package
type Config = nativesync.Config
type Snapshot = nativesync.Snapshot
type Runner = nativesync.Runner

// Backend uses pacman-conf, so its paths match native pacman operations.
func Backend(ctx context.Context, runner Runner) (nativesync.Backend, error) {
	if runner == nil {
		runner = nativesync.Run
	}
	readSetting := func(key string) (string, error) {
		data, _, err := runner(ctx, "pacman-conf", key)
		if err != nil {
			return "", fmt.Errorf("read pacman %s: %w", key, err)
		}
		value := strings.TrimSpace(string(data))
		if !filepath.IsAbs(value) || strings.ContainsAny(value, "\r\n\x00") {
			return "", fmt.Errorf("pacman %s must be one absolute path", key)
		}
		return filepath.EvalSymlinks(value)
	}
	db, err := readSetting("DBPath")
	if err != nil {
		return nativesync.Backend{}, err
	}
	root, err := readSetting("RootDir")
	if err != nil {
		return nativesync.Backend{}, err
	}
	return DatabaseBackend(db, root), nil
}

// DatabaseBackend is useful for inspecting an isolated installed database.
// Update checks always use the host pacman configuration and therefore only
// work when this backend was obtained using Backend.
func DatabaseBackend(db, root string) nativesync.Backend {
	return nativesync.Backend{Name: "pacman", Source: filepath.Clean(db) + "\n" + filepath.Clean(root), Companions: nativesync.PacmanCompanions,
		Read: func(ctx context.Context, _ Runner) ([]nativesync.Package, []nativesync.Config, string, error) {
			return readDatabase(ctx, db, root)
		}, Updates: checkUpdates}
}

func readRecord(root *os.Root, path string) ([]byte, error) {
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, fmt.Errorf("invalid pacman record %s", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if len(data) > 16<<20 {
		return nil, fmt.Errorf("pacman record too large")
	}
	return data, err
}

func readDatabase(ctx context.Context, db, root string) ([]Package, []Config, string, error) {
	if _, err := os.Lstat(filepath.Join(db, "db.lck")); err == nil {
		return nil, nil, "", fmt.Errorf("pacman transaction in progress; retry after it completes")
	} else if !os.IsNotExist(err) {
		return nil, nil, "", err
	}
	dir, err := os.OpenRoot(filepath.Join(db, "local"))
	if err != nil {
		return nil, nil, "", err
	}
	defer dir.Close()
	entries, err := os.ReadDir(filepath.Join(db, "local"))
	if err != nil {
		return nil, nil, "", err
	}
	packages, configs := []Package{}, []Config{}
	fingerprint := sha256.New()
	seen := map[string]bool{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, "", err
		}
		if entry.Name() == "ALPM_DB_VERSION" {
			continue
		}
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil, nil, "", fmt.Errorf("unexpected pacman local database entry %s", entry.Name())
		}
		desc, err := readRecord(dir, entry.Name()+"/desc")
		if err != nil {
			return nil, nil, "", err
		}
		files, err := readRecord(dir, entry.Name()+"/files")
		if err != nil {
			return nil, nil, "", err
		}
		fmt.Fprintf(fingerprint, "%s\x00%d\x00%s%d\x00%s", entry.Name(), len(desc), desc, len(files), files)
		fields, err := archpkg.Sections(desc)
		if err != nil {
			return nil, nil, "", err
		}
		one := func(key string) string {
			if len(fields[key]) == 1 {
				return fields[key][0]
			}
			return ""
		}
		name, version, arch, installed := one("NAME"), one("VERSION"), one("ARCH"), one("INSTALLDATE")
		if !archpkg.NamePattern.MatchString(name) || !archpkg.VersionPattern.MatchString(version) || !archpkg.ArchPattern.MatchString(arch) {
			return nil, nil, "", fmt.Errorf("invalid pacman package in %s", entry.Name())
		}
		if _, err := strconv.ParseUint(installed, 10, 64); err != nil {
			return nil, nil, "", fmt.Errorf("invalid pacman installation date")
		}
		if seen[name] {
			return nil, nil, "", fmt.Errorf("duplicate pacman package %s", name)
		}
		seen[name] = true
		epoch := "0"
		if prefix, rest, ok := strings.Cut(version, ":"); ok {
			epoch, version = prefix, rest
		}
		sep := strings.LastIndex(version, "-")
		p := Package{Name: name, Epoch: epoch, Version: version[:sep], Release: version[sep+1:], Arch: arch, InstalledAt: installed}
		packages = append(packages, p)
		list, err := archpkg.Sections(files)
		if err != nil {
			return nil, nil, "", err
		}
		owned := map[string]bool{}
		for _, path := range list["FILES"] {
			owned[path] = true
		}
		for _, line := range list["BACKUP"] {
			path, digest, ok := strings.Cut(line, "\t")
			// Some installed databases explicitly lack the packaged checksum
			// (for example image-managed pacman.conf/mirrorlist records).
			// Keep these files visible as unverifiable instead of losing inventory.
			if digest == "(null)" {
				digest = ""
			}
			decoded, e := hex.DecodeString(digest)
			if !ok || !archpkg.SafePath(path) || !owned[path] || e != nil || (digest != "" && len(decoded) != 16) {
				return nil, nil, "", fmt.Errorf("invalid pacman backup record in %s", name)
			}
			target := filepath.Join(root, filepath.FromSlash(path))
			// Configured alternate roots must not follow parent links outside
			// that root. Missing parents are reported as missing config files.
			parent, e := filepath.EvalSymlinks(filepath.Dir(target))
			if e == nil {
				rel, e := filepath.Rel(root, parent)
				if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
					return nil, nil, "", fmt.Errorf("backup path escapes pacman root: %s", path)
				}
			} else if !os.IsNotExist(e) {
				return nil, nil, "", e
			}
			configs = append(configs, Config{Package: p.ID(), Path: target, Digest: digest, Algorithm: 1})
		}
	}
	if _, err := os.Lstat(filepath.Join(db, "db.lck")); err == nil {
		return nil, nil, "", fmt.Errorf("pacman transaction started during observation")
	} else if !os.IsNotExist(err) {
		return nil, nil, "", err
	}
	sort.Slice(packages, func(i, j int) bool { return packages[i].ID() < packages[j].ID() })
	sort.Slice(configs, func(i, j int) bool { return configs[i].Path < configs[j].Path })
	return packages, configs, hex.EncodeToString(fingerprint.Sum(nil)), nil
}

func checkUpdates(ctx context.Context, runner Runner, packages []Package) ([]nativesync.Update, error) {
	out, code, err := runner(ctx, "checkupdates", "--nocolor")
	if code != 0 && code != 2 {
		return nil, fmt.Errorf("pacman-contrib checkupdates failed: %w", err)
	}
	updates := []nativesync.Update{}
	known := map[string]Package{}
	for _, p := range packages {
		known[p.Name] = p
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 4 || f[2] != "->" {
			return nil, fmt.Errorf("unrecognized checkupdates output")
		}
		p, ok := known[f[0]]
		version := p.Version + "-" + p.Release
		if p.Epoch != "0" {
			version = p.Epoch + ":" + version
		}
		if !ok || version != f[1] || !archpkg.VersionPattern.MatchString(f[3]) {
			return nil, fmt.Errorf("checkupdates inventory differs; synchronize again")
		}
		updates = append(updates, nativesync.Update{Package: p.Key(), Available: f[3], Repository: "pacman sync repositories"})
	}
	if (code == 2 && len(updates) != 0) || (code == 0 && len(updates) == 0) {
		return nil, fmt.Errorf("inconsistent checkupdates exit status and output")
	}
	return updates, nil
}

func Load(db string) (*Snapshot, error) {
	return nativesync.Load(db, nativesync.Backend{Name: "pacman"})
}
func Sync(ctx context.Context, db string, updates bool, runner Runner) (*Snapshot, error) {
	backend, err := Backend(ctx, runner)
	if err != nil {
		return nil, err
	}
	return nativesync.Sync(ctx, db, updates, runner, backend)
}
func AcceptConfig(ctx context.Context, db, path string, runner Runner) (string, error) {
	backend, err := Backend(ctx, runner)
	if err != nil {
		return "", err
	}
	return nativesync.AcceptConfig(ctx, db, path, runner, backend)
}
