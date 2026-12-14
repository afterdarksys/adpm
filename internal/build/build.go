// Package build writes an ADPM .adpm archive from local binaries, libraries, and wheels.
//
// Threats: staged filename collisions that would silently mix inputs. The
// builder does not certify that a bundled binary is benign. --sign with a
// key file writes an Ed25519 signature; a GPG key id still asks gpg for a
// detached signature.
package build

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/afterdarksys/adpm/internal/advisory"
	"github.com/afterdarksys/adpm/internal/permissions"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/afterdarksys/adpm/internal/state"
)

// Options are the adpm build flags.
type Options struct {
	RecipeProvenance                                map[string]any
	Advisory                                        advisory.Identity
	NoHooks                                         bool
	ConfigFiles                                     []string
	Replaces                                        []string
	ELFDependencies                                 bool
	BuildDependencies, Provides, Conflicts          []string
	Payload                                         string
	PreinstallAlternatives, PostinstallAlternatives []string
	Preinstall, Postinstall                         string
	Name, Version, Output, Platform, Compress       string
	Strip, Sign, SBOM, Detect, Relocate, Legacy     bool
	Record                                          bool
	Key, SourceDir, SourceURL, SourceRef, DB        string
	Binaries, Libraries, Python, Dependencies       []string
	Stdout, Stderr                                  io.Writer
}

// Result is the archive and the metadata embedded in it.
type Result struct {
	Archive  string
	Metadata map[string]any
}

var lookupGit = func(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// SelectCompression chooses the CPIO wrapper. Zstandard is the default.
// Legacy selects bzip2 unless an explicit compress value names another algorithm.
func SelectCompression(compress string, explicit, legacy bool) (string, error) {
	if legacy {
		if explicit && compress != "bzip2" && compress != "bz2" {
			return "", fmt.Errorf("--legacy uses bzip2 compression")
		}
		return "bzip2", nil
	}
	if compress == "" {
		return "zstd", nil
	}
	return compress, nil
}

// ParseDependency accepts NAME, NAME@CONSTRAINT, or NAME=VERSION.
func ParseDependency(value string) (string, string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", fmt.Errorf("invalid dependency: %q", value)
	}
	if name, constraint, ok := strings.Cut(value, "@"); ok {
		name = strings.TrimSpace(name)
		if name == "" {
			return "", "", fmt.Errorf("invalid dependency: %q", value)
		}
		constraint = strings.TrimSpace(constraint)
		if constraint == "" {
			constraint = "*"
		}
		return name, constraint, nil
	}
	if name, version, ok := strings.Cut(value, "="); ok {
		name = strings.TrimSpace(name)
		if name == "" {
			return "", "", fmt.Errorf("invalid dependency: %q", value)
		}
		return name, "=" + strings.TrimSpace(version), nil
	}
	return value, "*", nil
}

// CopyPayload copies file bytes and the portable permission bits.
func CopyPayload(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		same, err := sameContent(src, dst)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("payload filename collision: %s and %s", src, dst)
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := permissions.Check(src, info.Mode()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, info.Mode().Perm())
}

// BuildProvenance describes the inputs that were packed.
func BuildProvenance(binaries, libraries []string, sourceDir, sourceURL, sourceRef string) (map[string]any, error) {
	kind := "local-files"
	dir := ""
	dirty := false
	url, ref := sourceURL, sourceRef
	if sourceDir != "" {
		abs, err := filepath.Abs(expandUser(sourceDir))
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("source directory does not exist: %s", abs)
		}
		kind = "source"
		dir = abs
		if url == "" {
			url = lookupGit(abs, "remote", "get-url", "origin")
		}
		if ref == "" {
			ref = lookupGit(abs, "rev-parse", "HEAD")
		}
		dirty = lookupGit(abs, "status", "--porcelain") != ""
	}
	return map[string]any{
		"method":       "adpm-build",
		"source_kind":  kind,
		"source_dir":   dir,
		"source_url":   url,
		"source_ref":   ref,
		"source_dirty": dirty,
		"inputs": map[string]any{
			"binaries":  absoluteInputs(binaries),
			"libraries": absoluteInputs(libraries),
		},
		"command":  shellJoin(os.Args),
		"built_at": time.Now().UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z"),
		"host": map[string]any{
			"os":           runtime.GOOS,
			"architecture": runtime.GOARCH,
			"go":           runtime.Version(),
		},
	}, nil
}

// Platform detects the host platform name.
func Platform() (string, error) {
	switch runtime.GOOS + "-" + runtime.GOARCH {
	case "darwin-arm64":
		return "darwin-arm64", nil
	case "darwin-amd64":
		return "darwin-x86_64", nil
	case "linux-amd64":
		return "linux-x86_64", nil
	case "linux-arm64":
		return "linux-aarch64", nil
	default:
		return "", fmt.Errorf("unsupported platform: %s/%s", runtime.GOOS, runtime.GOARCH)
	}
}

// Build stages inputs and writes name-version.adpm.
func Build(opts Options) (Result, error) {
	if opts.NoHooks && (opts.Preinstall != "" || opts.Postinstall != "" || len(opts.PreinstallAlternatives) > 0 || len(opts.PostinstallAlternatives) > 0) {
		return Result{}, fmt.Errorf("--no-hooks cannot be combined with install scripts")
	}

	if _, err := state.EnsureIdentity(opts.Name, "package"); err != nil {
		return Result{}, err
	}
	if _, err := state.EnsureIdentity(opts.Version, "version"); err != nil {
		return Result{}, err
	}
	platform := opts.Platform
	if platform == "" {
		detected, err := Platform()
		if err != nil {
			return Result{}, err
		}
		platform = detected
	}
	compress := opts.Compress
	if opts.Legacy {
		compress = "bzip2"
	} else if compress == "" {
		compress = "zstd"
	}
	output := opts.Output
	if output == "" {
		output = "dist"
	}
	if err := os.MkdirAll(output, 0o755); err != nil {
		return Result{}, err
	}
	stage, err := os.MkdirTemp("", "adpm-build-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	for _, dir := range []string{"bin", "lib", "python"} {
		if err := os.MkdirAll(filepath.Join(stage, dir), 0o755); err != nil {
			return Result{}, err
		}
	}
	provenance, err := BuildProvenance(opts.Binaries, opts.Libraries, opts.SourceDir, opts.SourceURL, opts.SourceRef)
	if err != nil {
		return Result{}, err
	}
	if opts.RecipeProvenance != nil {
		provenance["recipe"] = opts.RecipeProvenance
	}
	dependencies := map[string]any{}
	for _, dependency := range opts.Dependencies {
		name, constraint, err := ParseDependency(dependency)
		if err != nil {
			return Result{}, err
		}
		if _, err := state.EnsureIdentity(name, "dependency"); err != nil {
			return Result{}, err
		}
		dependencies[name] = map[string]any{"type": "adpm", "version": constraint}
	}
	meta := map[string]any{
		"name":         opts.Name,
		"version":      opts.Version,
		"packager":     "After Dark Systems Package Manager",
		"platforms":    []string{platform},
		"dependencies": dependencies,
		"config_files": opts.ConfigFiles,
		"install": map[string]any{
			"requires_root":  false,
			"install_prefix": "~/.local",
			"post_install":   []any{},
		},
		"provenance": provenance,
	}

	if opts.Advisory != (advisory.Identity{}) {
		if !opts.Advisory.Valid() {
			return Result{}, fmt.Errorf("advisory identity requires a versioned PURL or exact ecosystem/name/version")
		}
		meta["advisory"] = opts.Advisory
	}
	for field, values := range map[string][]string{"build_dependencies": opts.BuildDependencies, "provides": opts.Provides, "conflicts": opts.Conflicts, "replaces": opts.Replaces} {
		declarations := map[string]any{}
		for _, value := range values {
			name, constraint, err := ParseDependency(value)
			if err != nil {
				return Result{}, err
			}
			if field == "provides" {
				constraint = strings.TrimPrefix(constraint, "=")
				if !resolve.ValidVersion(constraint) {
					return Result{}, fmt.Errorf("--provides requires NAME=VERSION")
				}
			}
			declarations[name] = constraint
		}
		if len(declarations) > 0 {
			meta[field] = declarations
		}
	}
	if _, err := resolve.FromMetadata(meta); err != nil {
		return Result{}, err
	}
	if _, err := resolve.Requirements(meta, "build_dependencies"); err != nil {
		return Result{}, err
	}
	stdout, stderr := opts.Stdout, opts.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	fmt.Fprintf(stdout, "Building ADPM package: %s v%s\n", opts.Name, opts.Version)
	if err := addFiles(opts.Binaries, filepath.Join(stage, "bin", platform), false); err != nil {
		return Result{}, err
	}
	if err := addFiles(opts.Libraries, filepath.Join(stage, "lib", platform), true); err != nil {
		return Result{}, err
	}
	if opts.Payload != "" {
		if err := copyPayloadTree(opts.Payload, filepath.Join(stage, "payload", platform)); err != nil {
			return Result{}, err
		}
	}
	if len(opts.ConfigFiles) > 64 {
		return Result{}, fmt.Errorf("at most 64 configuration files")
	}
	seenConfigs := map[string]bool{}
	for _, name := range opts.ConfigFiles {
		if name == "" || filepath.IsAbs(name) || filepath.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "\\") || seenConfigs[name] {
			return Result{}, fmt.Errorf("invalid or duplicate config path %q", name)
		}
		seenConfigs[name] = true
		path := filepath.Join(stage, "payload", platform, name)
		info, err := os.Lstat(path)
		if err != nil {
			return Result{}, err
		}
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return Result{}, fmt.Errorf("config must be a regular payload file of at most 1 MiB")
		}
	}
	if opts.ELFDependencies {
		if opts.Payload == "" || len(opts.Binaries) > 0 || len(opts.Libraries) > 0 {
			return Result{}, fmt.Errorf("--elf-dependencies requires a payload-only Linux root layout")
		}
		report, err := InspectELF(filepath.Join(stage, "payload", platform), platform)
		if err != nil {
			return Result{}, err
		}
		if err := addELFMetadata(meta, report); err != nil {
			return Result{}, err
		}
	}
	if opts.Relocate {
		opts.Detect = true
	}
	if opts.Detect {
		report, err := DetectNative(append(append([]string{}, opts.Binaries...), opts.Libraries...), platform, nil)
		if err != nil {
			return Result{}, err
		}
		if opts.Relocate {
			report.Relocated = true
		}
		meta["native_dependencies"] = report
		if len(report.Bundled) > 0 {
			if err := addFiles(report.Bundled, filepath.Join(stage, "lib", platform), true); err != nil {
				return Result{}, err
			}
		}
		for _, missing := range report.Unresolved {
			fmt.Fprintf(stdout, "unresolved native dependency: %s\n", missing)
		}
	}
	if opts.Relocate {
		binaries, libraries, err := stagedNative(stage, platform)
		if err != nil {
			return Result{}, err
		}
		if err := Relocate(binaries, libraries, platform, CommandRunner{}); err != nil {
			return Result{}, err
		}
	}
	for _, pkg := range opts.Python {
		if err := downloadWheel(stage, pkg); err != nil {
			return Result{}, err
		}
		dependencies[pkg] = map[string]any{"type": "python", "version": "latest"}
	}
	if opts.Strip {
		if err := stripStaged(stage, platform, stderr); err != nil {
			fmt.Fprintf(stderr, "warning: %v\n", err)
		}
	}
	if opts.SBOM {
		sbom, err := generateSBOM(stage)
		if err != nil {
			return Result{}, err
		}
		meta["sbom"] = sbom
	}
	if !opts.NoHooks && opts.Postinstall == "" && len(opts.PostinstallAlternatives) == 0 {
		if err := writeHook(stage, opts.Name, opts.Version); err != nil {
			return Result{}, err
		}
	}
	for _, phase := range []struct {
		name    string
		sources []string
	}{
		{"PREINSTALL", append([]string{opts.Preinstall}, opts.PreinstallAlternatives...)},
		{"POSTINSTALL", append([]string{opts.Postinstall}, opts.PostinstallAlternatives...)},
	} {
		seen := map[string]bool{}
		for _, source := range phase.sources {
			if source == "" {
				continue
			}
			ext := filepath.Ext(source)
			if ext != ".sash" && ext != ".py" {
				ext = ".sh"
			}
			if seen[ext] {
				return Result{}, fmt.Errorf("duplicate %s hook runtime %s", phase.name, ext)
			}
			seen[ext] = true
			info, err := os.Stat(source)
			if err != nil {
				return Result{}, err
			}
			if !info.Mode().IsRegular() {
				return Result{}, fmt.Errorf("%s must be a regular file", source)
			}
			if err := CopyPayload(source, filepath.Join(stage, phase.name+ext)); err != nil {
				return Result{}, err
			}
		}
	}
	encoded, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, "META.json"), append(encoded, '\n'), 0o644); err != nil {
		return Result{}, err
	}
	archive := filepath.Join(output, opts.Name+"-"+opts.Version+".adpm")
	if err := pkgarchive.WriteCPIO(stage, archive, compress); err != nil {
		return Result{}, err
	}
	fmt.Fprintf(stdout, "package created: %s\n", archive)
	if opts.Sign {
		if err := signArchive(archive, opts.Key); err != nil {
			return Result{}, err
		}
	}
	if opts.Record {
		if err := recordBuild(opts, archive, meta, provenance); err != nil {
			return Result{}, err
		}
	}
	return Result{Archive: archive, Metadata: meta}, nil
}

func addFiles(paths []string, dest string, libraries bool) error {
	if len(paths) == 0 {
		return nil
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, value := range paths {
		path := expandUser(value)
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("input not found: %s", path)
		}
		if info.IsDir() {
			entries, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				item := filepath.Join(path, entry.Name())
				itemInfo, err := os.Stat(item)
				if err != nil || !itemInfo.Mode().IsRegular() {
					continue
				}
				if libraries {
					if ok, _ := filepath.Match("*.so*", entry.Name()); !ok {
						dylib, _ := filepath.Match("*.dylib", entry.Name())
						if !dylib {
							continue
						}
					}
				} else if itemInfo.Mode()&0o111 == 0 {
					continue
				}
				if err := CopyPayload(item, filepath.Join(dest, entry.Name())); err != nil {
					return err
				}
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("input is not a file: %s", path)
		}
		if err := CopyPayload(path, filepath.Join(dest, filepath.Base(path))); err != nil {
			return err
		}
	}
	return nil
}

func stagedNative(stage, platform string) (binaries, libraries []string, err error) {
	binDir := filepath.Join(stage, "bin", platform)
	libDir := filepath.Join(stage, "lib", platform)
	binaries, err = nativeFiles(binDir)
	if err != nil {
		return nil, nil, err
	}
	libraries, err = nativeFiles(libDir)
	return binaries, libraries, err
}

func nativeFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if IsNative(path) {
			files = append(files, path)
		}
	}
	return files, nil
}

func downloadWheel(stage, pkg string) error {
	pip, err := exec.LookPath("pip")
	if err != nil {
		pip, err = exec.LookPath("pip3")
		if err != nil {
			return fmt.Errorf("pip is required to download %s", pkg)
		}
	}
	cmd := exec.Command(pip, "download", "--dest", filepath.Join(stage, "python"), "--no-deps", pkg)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return fmt.Errorf("failed to download %s: %s", pkg, msg)
	}
	return nil
}

func stripStaged(stage, platform string, stderr io.Writer) error {
	for _, kind := range []string{"bin", "lib"} {
		dir := filepath.Join(stage, kind, platform)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			cmd := exec.Command("strip", path)
			if out, err := cmd.CombinedOutput(); err != nil {
				fmt.Fprintf(stderr, "warning: failed to strip %s: %s\n", entry.Name(), strings.TrimSpace(string(out)))
			}
		}
	}
	return nil
}

func generateSBOM(stage string) (map[string]any, error) {
	components := []any{}
	libRoot := filepath.Join(stage, "lib")
	platforms, err := os.ReadDir(libRoot)
	if err == nil {
		for _, platform := range platforms {
			if !platform.IsDir() {
				continue
			}
			files, err := os.ReadDir(filepath.Join(libRoot, platform.Name()))
			if err != nil {
				return nil, err
			}
			for _, file := range files {
				if file.IsDir() {
					continue
				}
				path := filepath.Join(libRoot, platform.Name(), file.Name())
				sum, err := hashFile(path)
				if err != nil {
					return nil, err
				}
				components = append(components, map[string]any{
					"type":   "library",
					"name":   file.Name(),
					"purl":   "pkg:generic/" + file.Name(),
					"hashes": []any{map[string]any{"alg": "SHA-256", "content": sum}},
				})
			}
		}
	}
	wheels, err := filepath.Glob(filepath.Join(stage, "python", "*.whl"))
	if err != nil {
		return nil, err
	}
	for _, wheel := range wheels {
		sum, err := hashFile(wheel)
		if err != nil {
			return nil, err
		}
		filename := filepath.Base(wheel)
		parts := strings.Split(strings.TrimSuffix(filename, ".whl"), "-")
		if len(parts) < 5 {
			return nil, fmt.Errorf("invalid wheel filename %s", filename)
		}
		name := strings.ToLower(strings.ReplaceAll(parts[0], "_", "-"))
		version := parts[1]
		components = append(components, map[string]any{
			"type":    "library",
			"name":    name,
			"purl":    "pkg:pypi/" + url.PathEscape(name) + "@" + url.PathEscape(version),
			"version": version,
			"hashes":  []any{map[string]any{"alg": "SHA-256", "content": sum}},
		})
	}
	return map[string]any{"format": "cyclonedx-adpm-basic", "version": "1.0", "components": components}, nil
}

func writeHook(stage, name, version string) error {
	script := "#!/bin/bash\n# ADPM post-install hook\nset -e\nPACKAGE_NAME=" + shellQuote(name) + "\nPACKAGE_VERSION=" + shellQuote(version) + "\nexit 0\n"
	path := filepath.Join(stage, "INSTALL.sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return err
	}
	return nil
}

func signArchive(archive, key string) error {
	if ed25519KeyPath(key) {
		return sign.Sign(archive, key, "", time.Time{})
	}
	sum, err := hashFile(archive)
	if err != nil {
		return err
	}
	line := sum + "  " + filepath.Base(archive) + "\n"
	if err := os.WriteFile(archive+".sha256", []byte(line), 0o644); err != nil {
		return err
	}
	args := []string{"--detach-sign", "--armor"}
	if key != "" {
		args = append(args, "--default-key", key)
	}
	args = append(args, archive)
	cmd := exec.Command("gpg", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return fmt.Errorf("failed to sign package: %s", msg)
	}
	return nil
}

func ed25519KeyPath(key string) bool {
	return strings.Contains(key, "/") || strings.Contains(key, `\`) || strings.HasSuffix(key, ".json")
}

func recordBuild(opts Options, archive string, meta, provenance map[string]any) error {
	db, err := state.DatabasePath(opts.DB)
	if err != nil {
		return err
	}
	sum, err := hashFile(archive)
	if err != nil {
		return err
	}
	info, err := os.Stat(archive)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(archive)
	if err != nil {
		return err
	}
	builtAt, _ := provenance["built_at"].(string)
	_, err = state.RecordBuild(db, map[string]any{
		"name":         opts.Name,
		"version":      opts.Version,
		"archive_path": abs,
		"sha256":       sum,
		"size":         info.Size(),
		"built_at":     builtAt,
		"provenance":   provenance,
		"metadata":     meta,
	})
	return err
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func sameContent(left, right string) (bool, error) {
	a, err := os.ReadFile(left)
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(right)
	if err != nil {
		return false, err
	}
	if len(a) != len(b) {
		return false, nil
	}
	for i := range a {
		if a[i] != b[i] {
			return false, nil
		}
	}
	return true, nil
}

func absoluteInputs(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		abs, err := filepath.Abs(expandUser(value))
		if err != nil {
			out = append(out, value)
			continue
		}
		out = append(out, abs)
	}
	return out
}

func expandUser(path string) string {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return home
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	return path
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	return strings.Join(quoted, " ")
}
