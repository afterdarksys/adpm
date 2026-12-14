package install

import (
	"context"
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
	"github.com/afterdarksys/adpm/internal/repository"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/afterdarksys/adpm/internal/state"
)

// ResolveInstall resolves local or authenticated remote catalogs and applies one recoverable transaction.
// With planOnly it prints a JSON plan and does not install package files.
func (o Options) ResolveInstall(requests, catalogs []string, planOnly bool) error {
	if err := o.loadPolicy(); err != nil {
		return err
	}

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
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	trust, err := o.trustDirs()
	if err != nil {
		return err
	}
	remote := repository.Client{CacheDir: filepath.Join(db, "repository-cache"), TrustDirs: trust, Offline: o.Offline, HTTP: o.RepositoryHTTP, KeyScopes: o.policy.Repositories, RequireVersion: o.policy.RequireCatalogVersion}
	for _, catalog := range catalogs {
		if o.policy.DenyLocal && !repository.IsRemote(catalog) {
			return fmt.Errorf("security policy denies local repositories")
		}

		path, data, err := readCatalog(ctx, remote, catalog)
		if err != nil {
			return err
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
		if len(index.Packages) > 10000 {
			return fmt.Errorf("catalog exceeds 10000 packages")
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
			archive, err := catalogArchive(path, entry.DistPath)
			if err != nil {
				return err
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
	if o.ExpectedPlan != nil {
		// Compare canonical JSON so nil/empty optional fields normalize identically.
		actual, _ := json.Marshal(plan)
		expected, _ := json.Marshal(o.ExpectedPlan)
		if string(actual) != string(expected) {
			return fmt.Errorf("resolved package set differs from system lock; regenerate the lock explicitly")
		}
	}
	selected := map[string]bool{}
	for _, p := range plan {
		selected[p.Name] = true
	}
	removed := map[string]map[string]any{}
	for _, p := range candidates {
		if p.Installed && !selected[p.Name] {
			authorized := false
			for _, replacement := range plan {
				if resolve.Replaces(replacement, p) {
					authorized = true
				}
			}
			if !authorized {
				return fmt.Errorf("resolver attempted undeclared removal of %s", p.Name)
			}
			record, e := state.ReadInstalled(db, p.Name)
			if e != nil {
				return e
			}
			if e = o.validateTargetRecord(prefix, record); e != nil {
				return e
			}
			removed[p.Name] = record
		}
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
		configs                 *configPlan
	}
	var pending []prepared
	var paths []string
	for name, record := range removed {
		files, e := stringList(record["files"])
		if e != nil {
			return e
		}
		paths = append(paths, files...)
		paths = append(paths, filepath.Join(db, "installed", name+".json"))
	}
	owners := map[string]string{}
	for i, p := range plan {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.Installed {
			continue
		}
		dir := filepath.Join(stage, fmt.Sprint(i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		archive := filepath.Join(dir, "package.adpm")
		source := p.Archive
		isRemote := repository.IsRemote(source)
		if isRemote {
			source, err = remote.Artifact(ctx, p.Archive, p.SHA256)
			if err != nil {
				return err
			}
			if o.Verify || o.VerifyRequired || o.policy.RequireSignatures {
				if err := remote.VerifyArtifact(ctx, p.Archive, source); err != nil {
					return err
				}
			}
		}
		if err := copyFile(source, archive, 0600); err != nil {
			return err
		}
		sum, err := fileSHA256(archive)
		if err != nil {
			return err
		}
		if sum != p.SHA256 {
			return fmt.Errorf("catalog checksum mismatch for %s", p.Name)
		}
		if !isRemote && (o.Verify || o.VerifyRequired || o.policy.RequireSignatures) {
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
		if err := o.checkSecurityTree(root); err != nil {
			return err
		}
		if err := o.validateHooks(root); err != nil {
			return err
		}
		files, err := o.planFiles(root, prefix, platform)
		if err != nil {
			return err
		}
		if err := checkReplacementOwnership(db, p.Name, files, removed); err != nil {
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
		configs, err := o.prepareConfigs(root, prefix, platform, meta, current)
		if err != nil {
			return err
		}
		if err := checkReplacementOwnership(db, p.Name, configs.Sidecars, removed); err != nil {
			return err
		}
		for _, path := range configs.Sidecars {
			if owner, ok := owners[path]; ok {
				return fmt.Errorf("config proposal collides with %s payload: %s", owner, path)
			}
			owners[path] = p.Name
		}
		for _, record := range removed {
			for _, path := range files {
				keep, err := preserveModifiedConfig(record, path)
				if err != nil {
					return err
				}
				if keep {
					if _, declared := configs.Changes[path]; !declared {
						return fmt.Errorf("replacement would overwrite modified config %s", path)
					}
				}
			}
		}
		paths = append(paths, configs.Sidecars...)
		old, err := stringList(current["files"])
		if err != nil {
			return err
		}
		paths = append(paths, old...)
		paths = append(paths, files...)
		paths = append(paths, filepath.Join(db, "installed", p.Name+".json"))
		pending = append(pending, prepared{p, root, archive, platform, meta, current, files, configs})
	}
	if len(pending) == 0 {
		fmt.Fprintln(o.out(), "All requested dependencies are already satisfied.")
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.transaction(db, prefix, "dependency-plan", "1", nil, nil, func() error {
		// Pre-install hooks run against the old system, before any payload changes.
		for _, item := range pending {
			action := "install"
			if item.current != nil {
				action = "upgrade"
			}
			if err := o.runHook(item.root, "PREINSTALL.sh", db, prefix, item.platform, item.p.Name, item.p.Version, action); err != nil {
				return err
			}
		}
		for name, record := range removed {
			if err := removeOwnedFiles(db, name, record, o.checkpointAt); err != nil {
				return err
			}
			if _, err := state.RecordRemove(db, name, map[string]any{"reason": "replacement"}); err != nil {
				return err
			}
		}
		for _, item := range pending {
			if item.current != nil {
				if err := removeOwnedFiles(db, item.p.Name, item.current, o.checkpointAt); err != nil {
					return err
				}
			}
		}
		// All files are present before any post-install/configuration hook executes.
		for _, item := range pending {
			itemOptions := o
			itemOptions.configs = item.configs
			if err := itemOptions.copyPlatformFiles(item.root, prefix, item.platform); err != nil {
				return err
			}
			if err := itemOptions.applyConfigs(); err != nil {
				return err
			}
			o.checkpointAt("unpacked")
		}
		for _, item := range pending {
			action := "install"
			if item.current != nil {
				action = "upgrade"
			}
			if err := o.runHook(item.root, "POSTINSTALL.sh", db, prefix, item.platform, item.p.Name, item.p.Version, action); err != nil {
				return err
			}
		}
		// Capture permission/content baselines only after every configure hook, so a
		// later hook cannot bypass validation by changing an earlier package's files.
		for _, item := range pending {
			action := "install"
			if item.current != nil {
				action = "upgrade"
			}
			itemOptions := o
			itemOptions.configs = item.configs
			itemOptions.unpacked = true
			itemOptions.configured = true
			if err := itemOptions.applyAndRecord(db, prefix, item.root, item.archive, item.platform, item.meta, item.p.Name, item.p.Version, item.files, action, item.p.Archive); err != nil {
				return err
			}
			fmt.Fprintf(o.out(), "installed %s %s\n", item.p.Name, item.p.Version)
		}
		return nil
	}, paths...)
}

func readCatalog(ctx context.Context, client repository.Client, source string) (string, []byte, error) {
	if repository.IsRemote(source) {
		index, err := repository.IndexURL(source)
		if err != nil {
			return "", nil, err
		}
		data, err := client.Catalog(ctx, index)
		return index, data, err
	}
	path, err := filepath.Abs(source)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	if info.IsDir() {
		path = filepath.Join(path, "index.json")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("catalog must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, repository.MaxCatalog+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > repository.MaxCatalog {
		return "", nil, fmt.Errorf("catalog exceeds 8 MiB")
	}
	return path, data, nil
}

func catalogArchive(index, name string) (string, error) {
	if repository.IsRemote(index) {
		return repository.ArtifactURL(index, name)
	}
	archive, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(index), name))
	if err != nil {
		return "", err
	}
	base, err := filepath.EvalSymlinks(filepath.Dir(index))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, archive)
	if err != nil || escapes(rel) {
		return "", fmt.Errorf("catalog archive escapes repository")
	}
	return archive, nil
}

func checkReplacementOwnership(db, name string, files []string, removed map[string]map[string]any) error {
	doc, err := state.ReadOwners(db)
	if err != nil {
		return err
	}
	owners, _ := doc["files"].(map[string]any)
	for _, path := range files {
		owner, _ := owners[path].(map[string]any)
		pkg, _ := owner["package"].(string)
		if pkg != "" && pkg != name {
			if _, ok := removed[pkg]; !ok {
				return fmt.Errorf("file ownership conflict: %s owned by %s", path, pkg)
			}
		}
	}
	return nil
}
