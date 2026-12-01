package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	readelfNeeded = regexp.MustCompile(`Shared library: \[([^]]+)\]`)
	otoolRpath    = regexp.MustCompile(`(?m)^\s*path\s+(.+?)\s+\(offset`)
)

// ParseLDD returns resolved paths and unresolved sonames from ldd output.
func ParseLDD(output string) (resolved []string, unresolved []string) {
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "linux-vdso") {
			continue
		}
		if strings.Contains(line, "=> not found") {
			unresolved = append(unresolved, strings.TrimSpace(strings.SplitN(line, "=>", 2)[0]))
			continue
		}
		candidate := ""
		if strings.Contains(line, "=>") {
			candidate = strings.TrimSpace(strings.SplitN(line, "=>", 2)[1])
			if fields := strings.Fields(candidate); len(fields) > 0 {
				candidate = fields[0]
			}
		} else if fields := strings.Fields(line); len(fields) > 0 {
			candidate = fields[0]
		}
		if strings.HasPrefix(candidate, "/") {
			resolved = append(resolved, candidate)
		}
	}
	return resolved, unresolved
}

// ParseOtool returns absolute dylibs and unresolved loader-relative references.
func ParseOtool(output string) (resolved []string, unresolved []string) {
	lines := strings.Split(output, "\n")
	if len(lines) > 0 {
		lines = lines[1:]
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		reference := strings.SplitN(line, " (", 2)[0]
		switch {
		case strings.HasPrefix(reference, "/"):
			resolved = append(resolved, reference)
		case strings.HasPrefix(reference, "@rpath/"), strings.HasPrefix(reference, "@loader_path/"), strings.HasPrefix(reference, "@executable_path/"):
			unresolved = append(unresolved, reference)
		}
	}
	return resolved, unresolved
}

// ParseReadelf returns NEEDED sonames from readelf -d output.
func ParseReadelf(output string) []string {
	matches := readelfNeeded.FindAllStringSubmatch(output, -1)
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}
	return names
}

// IsSystemLibrary reports whether a path belongs to the platform C library or frameworks.
func IsSystemLibrary(path, platform string) bool {
	if strings.HasPrefix(platform, "darwin-") {
		return strings.HasPrefix(path, "/usr/lib/") || strings.HasPrefix(path, "/System/Library/")
	}
	return strings.HasPrefix(path, "/lib/") || strings.HasPrefix(path, "/lib64/") ||
		strings.HasPrefix(path, "/usr/lib/") || strings.HasPrefix(path, "/usr/lib64/")
}

// IsNative reports ELF and Mach-O files by magic, without trusting the filename.
func IsNative(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := f.Read(magic[:]); err != nil {
		return false
	}
	if string(magic[:]) == "\x7fELF" {
		return true
	}
	known := []string{
		"\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe",
		"\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf", "\xbe\xba\xfe\xca", "\xbf\xba\xfe\xca",
	}
	got := string(magic[:])
	for _, item := range known {
		if got == item {
			return true
		}
	}
	return false
}

// Inspector reports resolved and unresolved dependencies of one binary.
type Inspector func(path string) (resolved []string, unresolved []string, err error)

// NativeReport is the metadata recorded for detected native dependencies.
type NativeReport struct {
	Roots      []string `json:"roots"`
	Bundled    []string `json:"bundled"`
	Excluded   []string `json:"excluded"`
	Unresolved []string `json:"unresolved"`
	Relocated  bool     `json:"relocated,omitempty"`
}

// DetectNative recursively discovers bundleable non-system libraries.
func DetectNative(roots []string, platform string, inspect Inspector) (NativeReport, error) {
	if inspect == nil {
		inspect = func(path string) ([]string, []string, error) {
			return inspectNative(path, platform)
		}
	}
	initial := nativeRoots(roots)
	queue := append([]string(nil), initial...)
	inspected := map[string]struct{}{}
	bundled := map[string]struct{}{}
	excluded := map[string]struct{}{}
	unresolved := map[string]struct{}{}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		identity := current
		if info, err := os.Stat(current); err == nil && !info.IsDir() {
			if abs, err := filepath.Abs(current); err == nil {
				identity = abs
			}
		}
		if _, seen := inspected[identity]; seen {
			continue
		}
		inspected[identity] = struct{}{}
		resolved, missing, err := inspect(current)
		if err != nil {
			return NativeReport{}, err
		}
		for _, item := range missing {
			unresolved[item] = struct{}{}
		}
		for _, dependency := range resolved {
			if IsSystemLibrary(dependency, platform) {
				excluded[dependency] = struct{}{}
				continue
			}
			if _, err := os.Stat(dependency); err == nil {
				if _, seen := bundled[dependency]; !seen {
					bundled[dependency] = struct{}{}
					queue = append(queue, dependency)
				}
				continue
			}
			unresolved[dependency] = struct{}{}
		}
	}
	return NativeReport{
		Roots:      sortedKeys(listSet(initial)),
		Bundled:    sortedKeys(bundled),
		Excluded:   sortedKeys(excluded),
		Unresolved: sortedKeys(unresolved),
	}, nil
}

func listSet(values []string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}

func nativeRoots(paths []string) []string {
	var roots []string
	for _, value := range paths {
		path := expandUser(value)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.IsDir() {
			filepath.Walk(path, func(item string, info os.FileInfo, err error) error {
				if err == nil && info.Mode().IsRegular() && IsNative(item) {
					roots = append(roots, item)
				}
				return nil
			})
			continue
		}
		if info.Mode().IsRegular() && IsNative(path) {
			roots = append(roots, path)
		}
	}
	return roots
}

// CommandRunner lets tests observe relocation commands without the platform tool.
type CommandRunner struct {
	LookPath   func(string) (string, error)
	Run        func(argv []string) error
	References func(path string) ([]string, error)
}

func (r CommandRunner) look(name string) (string, error) {
	if r.LookPath != nil {
		return r.LookPath(name)
	}
	return exec.LookPath(name)
}

func (r CommandRunner) run(argv []string) error {
	if r.Run != nil {
		return r.Run(argv)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Relocate rewrites loader paths on the staged files.
func Relocate(binaries, libraries []string, platform string, runner CommandRunner) error {
	if strings.HasPrefix(platform, "linux-") {
		patchelf, err := runner.look("patchelf")
		if err != nil {
			return errRequired("patchelf is required for Linux relocation")
		}
		for _, binary := range binaries {
			if err := runner.run([]string{patchelf, "--set-rpath", "$ORIGIN/../lib", binary}); err != nil {
				return err
			}
		}
		for _, library := range libraries {
			if err := runner.run([]string{patchelf, "--set-rpath", "$ORIGIN", library}); err != nil {
				return err
			}
		}
		return nil
	}
	if !strings.HasPrefix(platform, "darwin-") {
		return errRequired("unsupported platform for relocation: " + platform)
	}
	installName, err := runner.look("install_name_tool")
	if err != nil {
		return errRequired("install_name_tool and otool are required for macOS relocation")
	}
	if _, err := runner.look("otool"); err != nil {
		return errRequired("install_name_tool and otool are required for macOS relocation")
	}
	names := map[string]struct{}{}
	libSet := map[string]struct{}{}
	for _, library := range libraries {
		names[filepath.Base(library)] = struct{}{}
		libSet[library] = struct{}{}
	}
	for _, current := range append(append([]string{}, binaries...), libraries...) {
		references, err := runner.references(current)
		if err != nil {
			return err
		}
		_, isLibrary := libSet[current]
		for _, reference := range references {
			if _, ok := names[filepath.Base(reference)]; !ok {
				continue
			}
			replacement := "@loader_path/../lib/" + filepath.Base(reference)
			if isLibrary {
				replacement = "@loader_path/" + filepath.Base(reference)
			}
			if err := runner.run([]string{installName, "-change", reference, replacement, current}); err != nil {
				return err
			}
		}
		if isLibrary {
			if err := runner.run([]string{installName, "-id", "@rpath/" + filepath.Base(current), current}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r CommandRunner) references(path string) ([]string, error) {
	if r.References != nil {
		return r.References(path)
	}
	otool, err := r.look("otool")
	if err != nil {
		return nil, errRequired("install_name_tool and otool are required for macOS relocation")
	}
	cmd := exec.Command(otool, "-L", path)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) > 0 {
		lines = lines[1:]
	}
	var refs []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		refs = append(refs, strings.SplitN(line, " (", 2)[0])
	}
	return refs, nil
}

type toolError struct{ message string }

func (e toolError) Error() string { return e.message }

func errRequired(message string) error { return toolError{message} }

func inspectNative(path, platform string) ([]string, []string, error) {
	if strings.HasPrefix(platform, "darwin-") {
		return inspectDarwin(path)
	}
	if ldd, err := exec.LookPath("ldd"); err == nil {
		cmd := exec.Command(ldd, path)
		out, runErr := cmd.CombinedOutput()
		if strings.TrimSpace(string(out)) != "" {
			resolved, unresolved := ParseLDD(string(out))
			if runErr != nil && len(resolved) == 0 && len(unresolved) == 0 {
				return nil, nil, runErr
			}
			return resolved, unresolved, nil
		}
	}
	readelf, err := exec.LookPath("readelf")
	if err != nil {
		return nil, nil, errRequired("ldd or readelf is required for Linux dependency detection")
	}
	cmd := exec.Command(readelf, "-d", path)
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, err
	}
	var resolved, unresolved []string
	for _, soname := range ParseReadelf(string(out)) {
		candidate := resolveSoname(soname, filepath.Dir(path))
		if candidate == "" {
			unresolved = append(unresolved, soname)
			continue
		}
		resolved = append(resolved, candidate)
	}
	return resolved, unresolved, nil
}

func inspectDarwin(path string) ([]string, []string, error) {
	otool, err := exec.LookPath("otool")
	if err != nil {
		return nil, nil, errRequired("otool is required for macOS dependency detection")
	}
	listed, err := exec.Command(otool, "-L", path).Output()
	if err != nil {
		return nil, nil, err
	}
	resolved, references := ParseOtool(string(listed))
	load, err := exec.Command(otool, "-l", path).Output()
	if err != nil {
		return nil, nil, err
	}
	var unresolved []string
	rpaths := otoolRpath.FindAllStringSubmatch(string(load), -1)
	parent := filepath.Dir(path)
	for _, reference := range references {
		var candidates []string
		switch {
		case strings.HasPrefix(reference, "@rpath/"):
			suffix := strings.TrimPrefix(reference, "@rpath/")
			for _, match := range rpaths {
				value := strings.ReplaceAll(match[1], "@loader_path", parent)
				value = strings.ReplaceAll(value, "@executable_path", parent)
				candidates = append(candidates, filepath.Join(value, suffix))
			}
		case strings.HasPrefix(reference, "@loader_path/"):
			candidates = []string{filepath.Join(parent, strings.TrimPrefix(reference, "@loader_path/"))}
		case strings.HasPrefix(reference, "@executable_path/"):
			candidates = []string{filepath.Join(parent, strings.TrimPrefix(reference, "@executable_path/"))}
		}
		found := ""
		for _, candidate := range candidates {
			if _, err := os.Stat(candidate); err == nil {
				found = candidate
				break
			}
		}
		if found != "" {
			resolved = append(resolved, found)
		} else {
			unresolved = append(unresolved, reference)
		}
	}
	return resolved, unresolved, nil
}

func resolveSoname(soname, origin string) string {
	for _, dir := range librarySearchPaths(origin) {
		candidate := filepath.Join(dir, soname)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func librarySearchPaths(origin string) []string {
	paths := []string{origin}
	for _, value := range strings.Split(os.Getenv("LD_LIBRARY_PATH"), string(os.PathListSeparator)) {
		if value != "" {
			paths = append(paths, value)
		}
	}
	paths = append(paths, "/usr/local/lib", "/lib", "/lib64", "/usr/lib", "/usr/lib64")
	for _, base := range []string{"/lib", "/usr/lib"} {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && strings.HasSuffix(entry.Name(), "-linux-gnu") {
				paths = append(paths, filepath.Join(base, entry.Name()))
			}
		}
	}
	return paths
}

func sortedKeys(values map[string]struct{}) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
