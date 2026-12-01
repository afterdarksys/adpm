package install

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/afterdarksys/adpm/internal/build"
	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/afterdarksys/adpm/internal/state"
)

// ResolveInstall resolves local catalogs and applies one recoverable transaction.
// With planOnly it prints a JSON plan and does not install package files.
func (o Options) ResolveInstall(requests, catalogs []string, planOnly bool) error {
	db, prefix, err := o.paths()
	if err != nil {
		return err
	}
	unlock, err := lockInstall(db)
	if err != nil {
		return err
	}
	defer unlock()
	if err := o.prepareTarget(db, prefix); err != nil {
		return err
	}
	if err := checkPending(db); err != nil {
		return err
	}
	candidates, err := installedPackages(db)
	if err != nil {
		return err
	}
	for _, catalog := range catalogs {
		path, err := filepath.Abs(catalog)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			path = filepath.Join(path, "index.json")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if len(data) > 8<<20 {
			return fmt.Errorf("catalog exceeds 8 MiB")
		}
		var index struct {
			Packages []struct {
				Name, Version, Architecture string
				DistPath                    string         `json:"dist_path"`
				SHA256                      string         `json:"sha256"`
				Metadata                    map[string]any `json:"metadata"`
			}
		}
		if err := json.Unmarshal(data, &index); err != nil {
			return err
		}
		for _, entry := range index.Packages {
			p, err := resolve.FromMetadata(entry.Metadata)
			if err != nil {
				return err
			}
			if p.Name != entry.Name || p.Version != entry.Version {
				return fmt.Errorf("catalog identity differs from metadata")
			}
			platform, err := o.compatiblePlatform(entry.Metadata)
			if err != nil {
				continue
			}
			if arch := entry.Architecture; arch != "" && arch != "all" && arch != "platform-agnostic" && arch != platform {
				continue
			}
			if entry.DistPath == "" || filepath.IsAbs(entry.DistPath) {
				return fmt.Errorf("catalog archive must be a relative path")
			}
			archive, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(path), entry.DistPath))
			if err != nil {
				return err
			}
			base, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(base, archive)
			if err != nil || escapes(rel) {
				return fmt.Errorf("catalog archive escapes repository")
			}
			digest, err := hex.DecodeString(entry.SHA256)
			if err != nil || len(digest) != 32 {
				return fmt.Errorf("catalog requires SHA-256 for %s", p.Name)
			}
			p.Archive = archive
			p.SHA256 = strings.ToLower(entry.SHA256)
			candidates = append(candidates, p)
		}
	}
	var roots []resolve.Requirement
	for _, request := range requests {
		name, constraint, err := build.ParseDependency(request)
		if err != nil {
			return err
		}
		if _, err := state.EnsureIdentity(name, "package"); err != nil {
			return err
		}
		roots = append(roots, resolve.Requirement{Name: name, Constraint: constraint, From: "request"})
	}
	plan, err := resolve.Solve(candidates, roots)
	if err != nil {
		return err
	}
	if planOnly {
		encoder := json.NewEncoder(o.out())
		encoder.SetIndent("", "  ")
		return encoder.Encode(plan)
	}
	stage, err := o.makeStage(db)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	type prepared struct {
		p                       resolve.Package
		root, archive, platform string
		meta, current           map[string]any
		files                   []string
	}
	var pending []prepared
	var paths []string
	owners := map[string]string{}
	for i, p := range plan {
		if p.Installed {
			continue
		}
		dir := filepath.Join(stage, fmt.Sprint(i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		archive := filepath.Join(dir, "package.adpm")
		if err := copyFile(p.Archive, archive, 0600); err != nil {
			return err
		}
		sum, err := fileSHA256(archive)
		if err != nil {
			return err
		}
		if sum != p.SHA256 {
			return fmt.Errorf("catalog checksum mismatch for %s", p.Name)
		}
		if o.Verify || o.VerifyRequired {
			for _, suffix := range []string{sign.SigSuffix, ".asc", ".sha256"} {
				src := p.Archive + suffix
				if _, err := os.Stat(src); err == nil {
					if err := copyFile(src, archive+suffix, 0600); err != nil {
						return err
					}
				} else if !os.IsNotExist(err) {
					return err
				}
			}
			if err := o.verifyArchive(archive); err != nil {
				return err
			}
		}
		root := filepath.Join(dir, "tree")
		if err := os.MkdirAll(root, 0700); err != nil {
			return err
		}
		if err := pkgarchive.ExtractAuto(archive, root); err != nil {
			return err
		}
		meta, err := readMeta(root)
		if err != nil {
			return err
		}
		actual, err := resolve.FromMetadata(meta)
		if err != nil {
			return err
		}
		expected := p
		expected.Archive = ""
		expected.SHA256 = ""
		if !reflect.DeepEqual(actual, expected) {
			return fmt.Errorf("archive dependency metadata differs from catalog for %s", p.Name)
		}
		platform, err := o.compatiblePlatform(meta)
		if err != nil {
			return err
		}
		// pip mutates files outside the managed transaction. Distro sets require
		// Python files staged in payload just like target-root installations.
		wheels, err := filepath.Glob(filepath.Join(root, "python", "*.whl"))
		if err != nil {
			return err
		}
		if len(wheels) > 0 {
			return fmt.Errorf("resolved installs require Python files staged in payload")
		}
		if err := o.validateHooks(root); err != nil {
			return err
		}
		files, err := o.planFiles(root, prefix, platform)
		if err != nil {
			return err
		}
		if err := state.CheckOwnership(db, p.Name, files); err != nil {
			return err
		}
		for _, file := range files {
			if owner, ok := owners[file]; ok && owner != p.Name {
				return fmt.Errorf("planned file collision: %s and %s own %s", owner, p.Name, file)
			}
			owners[file] = p.Name
		}
		current, err := state.ReadInstalled(db, p.Name)
		if err != nil {
			return err
		}
		if err := o.validateTargetRecord(prefix, current); err != nil {
			return err
		}
		old, err := stringList(current["files"])
		if err != nil {
			return err
		}
		paths = append(paths, old...)
		paths = append(paths, files...)
		paths = append(paths, filepath.Join(db, "installed", p.Name+".json"))
		pending = append(pending, prepared{p, root, archive, platform, meta, current, files})
	}
	if len(pending) == 0 {
		fmt.Fprintln(o.out(), "All requested dependencies are already satisfied.")
		return nil
	}
	return o.transaction(db, prefix, "dependency-plan", "1", nil, nil, func() error {
		for _, item := range pending {
			action := "install"
			if item.current != nil {
				action = "upgrade"
			}
			if err := o.runHook(item.root, "PREINSTALL.sh", db, prefix, item.platform, item.p.Name, item.p.Version, action); err != nil {
				return err
			}
			if item.current != nil {
				if err := removeOwnedFiles(db, item.p.Name, item.current); err != nil {
					return err
				}
			}
			// Record the durable repository path, while installation consumes the verified staged tree.
			if err := o.applyAndRecord(db, prefix, item.root, item.archive, item.platform, item.meta, item.p.Name, item.p.Version, item.files, action, item.p.Archive); err != nil {
				return err
			}
			fmt.Fprintf(o.out(), "installed %s %s\n", item.p.Name, item.p.Version)
		}
		return nil
	}, paths...)
}
