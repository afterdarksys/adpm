package build

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/afterdarksys/adpm/internal/advisory"
	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/repository"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/state"
	"gopkg.in/yaml.v3"
)

// Recipe commands execute on the host, with the caller's privileges. Workspaces
// stage inputs and output but are not sandboxes or reproducible toolchains.
type Recipe struct {
	Schema  int    `yaml:"schema"`
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
	Source  struct {
		Path   string `yaml:"path"`
		URL    string `yaml:"url"`
		SHA256 string `yaml:"sha256"`
		Subdir string `yaml:"subdir"`
	} `yaml:"source"`
	Prefix            string            `yaml:"prefix"`
	Tools             []string          `yaml:"tools"`
	Environment       map[string]string `yaml:"environment"`
	Dependencies      []string          `yaml:"dependencies"`
	BuildDependencies []string          `yaml:"build_dependencies"`
	ConfigFiles       []string          `yaml:"config_files"`
	Steps             struct {
		Prepare string `yaml:"prepare"`
		Build   string `yaml:"build"`
		Check   string `yaml:"check"`
		Install string `yaml:"install"`
	} `yaml:"steps"`
}

type RecipeOptions struct {
	Package  Options
	WorkDir  string
	KeepWork bool
	Timeout  time.Duration
	Jobs     int
}

func LoadRecipe(path string) (Recipe, []byte, error) {
	var recipe Recipe
	f, err := os.Open(path)
	if err != nil {
		return recipe, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return recipe, nil, err
	}
	if len(data) > 1<<20 {
		return recipe, nil, fmt.Errorf("recipe exceeds 1 MiB")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&recipe); err != nil {
		return recipe, nil, fmt.Errorf("recipe: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return recipe, nil, fmt.Errorf("recipe must contain exactly one YAML document")
	}
	if recipe.Schema != 1 {
		return recipe, nil, fmt.Errorf("recipe schema must be 1")
	}
	if (recipe.Source.Path == "") == (recipe.Source.URL == "") {
		return recipe, nil, fmt.Errorf("recipe source needs exactly one of path or url")
	}
	if recipe.Steps.Build == "" || recipe.Steps.Install == "" {
		return recipe, nil, fmt.Errorf("recipe steps.build and steps.install are required")
	}
	if recipe.Prefix == "" {
		recipe.Prefix = "/usr"
	}
	if !filepath.IsAbs(recipe.Prefix) || filepath.Clean(recipe.Prefix) != recipe.Prefix || strings.ContainsAny(recipe.Prefix, "\x00\r\n") {
		return recipe, nil, fmt.Errorf("recipe prefix must be a clean absolute path")
	}
	if recipe.Source.Subdir != "" && (filepath.IsAbs(recipe.Source.Subdir) || filepath.Clean(recipe.Source.Subdir) != recipe.Source.Subdir || recipe.Source.Subdir == ".." || strings.HasPrefix(recipe.Source.Subdir, "../")) {
		return recipe, nil, fmt.Errorf("source.subdir must stay inside source")
	}
	if recipe.Source.SHA256 != "" {
		digest, err := hex.DecodeString(recipe.Source.SHA256)
		if err != nil || len(digest) != 32 {
			return recipe, nil, fmt.Errorf("source.sha256 must be a SHA-256 hex digest")
		}
	}
	for key, value := range recipe.Environment {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(key) || strings.ContainsRune(value, 0) {
			return recipe, nil, fmt.Errorf("invalid recipe environment variable")
		}
		switch key {
		case "DESTDIR", "PREFIX", "SOURCE_DIR", "BUILD_DIR", "JOBS", "PATH", "BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS":
			return recipe, nil, fmt.Errorf("recipe cannot override reserved environment variable %s", key)
		}
	}
	return recipe, data, nil
}

// BuildRecipe snapshots source, executes ordered phases, and packages DESTDIR.
func BuildRecipe(ctx context.Context, recipePath string, settings RecipeOptions) (result Result, err error) {
	recipePath, err = filepath.Abs(expandUser(recipePath))
	if err != nil {
		return result, err
	}
	recipe, raw, err := LoadRecipe(recipePath)
	if err != nil {
		return result, err
	}
	opts := settings.Package
	if opts.Name == "" {
		opts.Name = recipe.Name
	}
	if opts.Version == "" {
		opts.Version = recipe.Version
	}
	if _, err := state.EnsureIdentity(opts.Name, "package"); err != nil {
		return result, err
	}
	if _, err := state.EnsureIdentity(opts.Version, "version"); err != nil {
		return result, err
	}
	if opts.Advisory.Ecosystem != "" {
		if opts.Advisory.Name == "" {
			opts.Advisory.Name = opts.Name
		}
		if opts.Advisory.Version == "" {
			opts.Advisory.Version = opts.Version
		}
	}
	if opts.NoHooks && (opts.Preinstall != "" || opts.Postinstall != "" || len(opts.PreinstallAlternatives)+len(opts.PostinstallAlternatives) > 0) {
		return result, fmt.Errorf("--no-hooks cannot be combined with install scripts")
	}
	if opts.Advisory != (advisory.Identity{}) && !opts.Advisory.Valid() {
		return result, fmt.Errorf("invalid advisory identity")
	}
	if opts.Payload != "" || opts.SourceDir != "" || len(opts.Binaries)+len(opts.Libraries)+len(opts.Python) > 0 || opts.Detect || opts.Relocate || opts.Strip {
		return result, fmt.Errorf("recipe mode cannot combine payload, source-dir, binaries, libraries, python, detect-dependencies, relocate, or strip")
	}
	if settings.Jobs < 1 || settings.Timeout <= 0 {
		return result, fmt.Errorf("recipe jobs and timeout must be positive")
	}
	if opts.Platform == "" {
		opts.Platform, err = Platform()
		if err != nil {
			return result, err
		}
	}
	switch opts.Compress {
	case "", "gzip", "gz", "zstd", "zst", "xz", "bzip2", "bz2":
	default:
		return result, fmt.Errorf("unsupported compression %q", opts.Compress)
	}
	opts.Dependencies = append(recipe.Dependencies, opts.Dependencies...)
	opts.BuildDependencies = append(recipe.BuildDependencies, opts.BuildDependencies...)
	opts.ConfigFiles = append(recipe.ConfigFiles, opts.ConfigFiles...)
	if err := checkBuildRequirements(opts.BuildDependencies, opts.DB); err != nil {
		return result, err
	}
	// Validate dependency syntax before executing any recipe code.
	for _, values := range [][]string{opts.Dependencies, opts.BuildDependencies, opts.Provides, opts.Conflicts, opts.Replaces} {
		declarations := map[string]any{}
		for _, value := range values {
			name, constraint, e := ParseDependency(value)
			if e != nil {
				return result, e
			}
			declarations[name] = constraint
		}
		if _, e := resolve.Requirements(map[string]any{"requirements": declarations}, "requirements"); e != nil {
			return result, e
		}
	}
	tools := map[string]string{}
	for _, tool := range append([]string{"bash"}, recipe.Tools...) {
		if strings.ContainsAny(tool, "/\\") || tool == "" {
			return result, fmt.Errorf("tools must be executable names on PATH")
		}
		path, e := exec.LookPath(tool)
		if e != nil {
			return result, fmt.Errorf("build tool %s is required: %w", tool, e)
		}
		tools[tool] = path
	}
	output := opts.Output
	if output == "" {
		output = "dist"
	}
	output, err = filepath.Abs(expandUser(output))
	if err != nil {
		return result, err
	}
	sourcePath := ""
	if recipe.Source.Path != "" {
		sourcePath = recipe.Source.Path
		if !filepath.IsAbs(sourcePath) {
			sourcePath = filepath.Join(filepath.Dir(recipePath), sourcePath)
		}
		sourcePath, err = filepath.EvalSymlinks(sourcePath)
		if err != nil {
			return result, err
		}
	}
	workParent := settings.WorkDir
	if workParent != "" {
		workParent, err = filepath.Abs(expandUser(workParent))
		if err != nil {
			return result, err
		}
		if err = os.MkdirAll(workParent, 0700); err != nil {
			return result, err
		}
	}
	work, err := os.MkdirTemp(workParent, "adpm-source-build-")
	if err != nil {
		return result, err
	}
	work, err = filepath.EvalSymlinks(work)
	if err != nil {
		return result, err
	}
	stdout, stderr := opts.Stdout, opts.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	if settings.KeepWork {
		fmt.Fprintf(stderr, "Build workspace retained: %s\n", work)
	} else {
		defer os.RemoveAll(work)
	}
	if sourcePath != "" && inside(sourcePath, work) {
		return result, fmt.Errorf("workspace must be outside the source tree")
	}
	if err = os.MkdirAll(output, 0755); err != nil {
		return result, err
	}
	output, err = filepath.EvalSymlinks(output)
	if err != nil {
		return result, err
	}
	if sourcePath != "" && sourcePath == output {
		return result, fmt.Errorf("output must not be the source directory")
	}
	lock, err := os.OpenFile(filepath.Join(output, "."+opts.Name+"-"+opts.Version+".build.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return result, err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return result, fmt.Errorf("another recipe build is publishing this package: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	log, err := os.CreateTemp(output, opts.Name+"-"+opts.Version+"-build-*.log")
	if err != nil {
		return result, err
	}
	logPath := log.Name()
	defer func() {
		err = errors.Join(err, log.Sync(), log.Close())
		if err != nil {
			err = fmt.Errorf("%w (build log: %s)", err, logPath)
		}
	}()
	fmt.Fprintf(stderr, "Build log: %s\n", logPath)
	src, buildDir, dest := filepath.Join(work, "source"), filepath.Join(work, "build"), filepath.Join(work, "destdir")
	for _, dir := range []string{src, buildDir, dest, filepath.Join(work, "scripts")} {
		if err = os.MkdirAll(dir, 0755); err != nil {
			return result, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, settings.Timeout)
	defer cancel()
	sourceDigest := ""
	if sourcePath != "" {
		info, e := os.Stat(sourcePath)
		if e != nil {
			return result, e
		}
		if info.IsDir() {
			opts.SourceDir = sourcePath
			if recipe.Source.SHA256 != "" {
				return result, fmt.Errorf("source.sha256 is for archives; local directories are fingerprinted automatically")
			}
			if err = copyRecipeSource(sourcePath, src, output); err != nil {
				return result, err
			}
		} else {
			if recipe.Source.SHA256 == "" {
				return result, fmt.Errorf("source archives require source.sha256")
			}
			// Hash the private copy, so extraction consumes exactly the verified bytes.
			archive := filepath.Join(work, "source.archive")
			if err = CopyPayload(sourcePath, archive); err != nil {
				return result, err
			}
			sourceDigest, err = hashFile(archive)
			if err != nil {
				return result, err
			}
			if !strings.EqualFold(sourceDigest, recipe.Source.SHA256) {
				return result, fmt.Errorf("source checksum mismatch")
			}
			if err = pkgarchive.ExtractAuto(archive, src); err != nil {
				return result, err
			}
		}
	} else {
		if recipe.Source.SHA256 == "" {
			return result, fmt.Errorf("remote source requires source.sha256")
		}
		client := repository.Client{CacheDir: filepath.Join(work, "downloads")}
		archive, e := client.Artifact(ctx, recipe.Source.URL, recipe.Source.SHA256)
		if e != nil {
			return result, e
		}
		sourceDigest = strings.ToLower(recipe.Source.SHA256)
		if err = pkgarchive.ExtractAuto(archive, src); err != nil {
			return result, err
		}
		opts.SourceURL = recipe.Source.URL
	}
	treeDigest, err := sourceTreeDigest(src)
	if err != nil {
		return result, err
	}
	cwd := src
	if recipe.Source.Subdir != "" {
		cwd, err = filepath.EvalSymlinks(filepath.Join(src, recipe.Source.Subdir))
		if err != nil {
			return result, err
		}
		if !inside(src, cwd) {
			return result, fmt.Errorf("source.subdir escapes source")
		}
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return result, fmt.Errorf("source working directory does not exist")
	}
	env := recipeEnvironment(recipe.Environment, map[string]string{"DESTDIR": dest, "PREFIX": recipe.Prefix, "SOURCE_DIR": cwd, "BUILD_DIR": buildDir, "JOBS": fmt.Sprint(settings.Jobs)})
	recipeDigest := sha256.Sum256(raw)
	phases := []string{}
	for _, phase := range []struct{ name, script string }{{"prepare", recipe.Steps.Prepare}, {"build", recipe.Steps.Build}, {"check", recipe.Steps.Check}, {"install", recipe.Steps.Install}} {
		if phase.script == "" {
			continue
		}
		fmt.Fprintf(io.MultiWriter(stdout, log), "==> %s\n", phase.name)
		script := filepath.Join(work, "scripts", phase.name+".sh")
		if err = os.WriteFile(script, []byte(phase.script), 0600); err != nil {
			return result, err
		}
		if err = runBuildPhase(ctx, tools["bash"], script, cwd, env, io.MultiWriter(stdout, log), io.MultiWriter(stderr, log)); err != nil {
			return result, fmt.Errorf("recipe %s failed: %w", phase.name, err)
		}
		phases = append(phases, phase.name)
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	files := 0
	if err = filepath.Walk(dest, func(_ string, info os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if !info.IsDir() {
			files++
		}
		return nil
	}); err != nil {
		return result, err
	}
	if files == 0 {
		return result, fmt.Errorf("recipe installed no payload files into DESTDIR")
	}
	opts.RecipeProvenance = map[string]any{"schema": 1, "recipe_sha256": fmt.Sprintf("%x", recipeDigest), "source_tree_sha256": treeDigest, "source_archive_sha256": sourceDigest, "phases": phases, "tools": tools, "execution": "host", "prefix": recipe.Prefix, "jobs": settings.Jobs, "log_path": logPath}
	opts.Payload = dest
	if opts.Preinstall == "" && opts.Postinstall == "" && len(opts.PreinstallAlternatives)+len(opts.PostinstallAlternatives) == 0 {
		opts.NoHooks = true
	}
	record := opts.Record
	opts.Record = false
	opts.Output = filepath.Join(work, "package")
	opts.Stdout = log
	opts.Stderr = io.MultiWriter(stderr, log)
	result, err = Build(opts)
	if err != nil {
		return result, err
	}
	final := filepath.Join(output, filepath.Base(result.Archive))
	// A failed compile/test/sign never replaces an existing release archive.
	for _, suffix := range []string{".sha256", ".adpmsig", ".asc", ""} {
		from := result.Archive + suffix
		if _, e := os.Stat(from); os.IsNotExist(e) && suffix != "" {
			continue
		} else if e != nil {
			return result, e
		}
		if err = publishBuildFile(from, final+suffix); err != nil {
			return result, err
		}
	}
	// Remove old sidecars which this successful build did not produce.
	for _, suffix := range []string{".sha256", ".adpmsig", ".asc"} {
		if _, e := os.Stat(result.Archive + suffix); os.IsNotExist(e) {
			if e := os.Remove(final + suffix); e != nil && !os.IsNotExist(e) {
				return result, e
			}
		}
	}
	result.Archive = final
	if record {
		provenance, _ := result.Metadata["provenance"].(map[string]any)
		if err = recordBuild(opts, final, result.Metadata, provenance); err != nil {
			return result, err
		}
	}
	fmt.Fprintf(stdout, "package created: %s\n", final)
	return result, nil
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func recipeEnvironment(extra, reserved map[string]string) []string {
	values := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
	}
	// Prevent implicit startup scripts from changing the managed phase runner.
	for _, key := range []string{"BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS"} {
		delete(values, key)
	}
	for key, value := range extra {
		values[key] = value
	}
	for key, value := range reserved {
		values[key] = value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func runBuildPhase(ctx context.Context, bash, script, dir string, env []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-euo", "pipefail", script)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func copyRecipeSource(source, dest, output string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path != source && (info.Name() == ".git" || path == output) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(link) || !inside(source, filepath.Join(filepath.Dir(path), link)) {
				return fmt.Errorf("source symlink escapes tree: %s", rel)
			}
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported source file: %s", rel)
		}
		return CopyPayload(path, target)
	})
}

func sourceTreeDigest(root string) (string, error) {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		content := ""
		if info.Mode().IsRegular() {
			content, err = hashFile(path)
		} else if info.Mode()&os.ModeSymlink != 0 {
			content, err = os.Readlink(path)
		}
		if err != nil {
			return err
		}
		return encoder.Encode([]any{filepath.ToSlash(rel), uint32(info.Mode()), content})
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func checkBuildRequirements(values []string, db string) error {
	if len(values) == 0 {
		return nil
	}
	db, err := state.DatabasePath(db)
	if err != nil {
		return err
	}
	records, err := state.ListInstalled(db)
	if err != nil {
		return err
	}
	packages := []resolve.Package{}
	for _, record := range records {
		p, err := resolve.FromMetadata(record)
		if err != nil {
			return err
		}
		packages = append(packages, p)
	}
	for _, value := range values {
		name, constraint, err := ParseDependency(value)
		if err != nil {
			return err
		}
		requirements, err := resolve.Requirements(map[string]any{"build_dependencies": map[string]any{name: constraint}}, "build_dependencies")
		if err != nil {
			return err
		}
		matched := false
		for _, p := range packages {
			if resolve.Satisfies(p, requirements[0]) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("build dependency %s is not installed in ADPM database %s; install it before building", value, db)
		}
	}
	return nil
}

func publishBuildFile(source, dest string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dest), ".adpm-publish-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(0644)
	}
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(out.Name(), dest); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
