// Package systembuild assembles new root filesystems from resolved system templates.
package systembuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/afterdarksys/adpm/internal/build"
	"github.com/afterdarksys/adpm/internal/install"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/afterdarksys/adpm/internal/templates"
	"gopkg.in/yaml.v3"
)

type File struct {
	Path    string `yaml:"path"`
	Content string `yaml:"content"`
	Mode    uint32 `yaml:"mode,omitempty"`
}
type Manifest struct {
	Name         string   `yaml:"name"`
	Platform     string   `yaml:"platform"`
	Repositories []string `yaml:"repositories"`
	Packages     []string `yaml:"packages"`
	Overlays     []string `yaml:"overlays"`
	Files        []File   `yaml:"files"`
}
type Lock struct {
	Schema   int                `json:"schema"`
	Template templates.Resolved `json:"template"`
	Overlays map[string]string  `json:"overlays"`
	Packages []resolve.Package  `json:"packages"`
}
type Options struct {
	Output   string
	Locked   string
	PlanOnly bool
	Install  install.Options
}

func Validate(r templates.Resolved) (Manifest, error) {
	var m Manifest
	if r.Kind != "system" {
		return m, fmt.Errorf("expected a system template")
	}
	data, err := yaml.Marshal(r.Document)
	if err != nil {
		return m, err
	}
	if err = templates.Decode(data, &m); err != nil {
		return m, err
	}
	if m.Name == "" {
		return m, fmt.Errorf("system name is required")
	}
	switch m.Platform {
	case "linux-x86_64", "linux-aarch64", "darwin-x86_64", "darwin-arm64":
	default:
		return m, fmt.Errorf("unsupported system platform %q", m.Platform)
	}
	if len(m.Packages) > 0 && len(m.Repositories) == 0 {
		return m, fmt.Errorf("packages require repositories")
	}
	for _, request := range m.Packages {
		name, _, err := build.ParseDependency(request)
		if err != nil {
			return m, err
		}
		if _, err := state.EnsureIdentity(name, "package"); err != nil {
			return m, err
		}
	}
	for _, f := range m.Files {
		if err := safePath(f.Path); err != nil {
			return m, err
		}
		if err := safeMode(os.FileMode(f.Mode)); err != nil {
			return m, err
		}
	}
	return m, nil
}

func Run(ctx context.Context, r templates.Resolved, o Options) (Lock, error) {
	lock := Lock{Schema: 1, Template: r, Overlays: map[string]string{}, Packages: []resolve.Package{}}
	m, err := Validate(r)
	if err != nil {
		return lock, err
	}
	// Copy overlays before planning, and hash the private copy used for the build.
	parent := ""
	if !o.PlanOnly {
		if o.Output == "" {
			return lock, fmt.Errorf("system build requires --output")
		}
		o.Output, err = filepath.Abs(o.Output)
		if err != nil {
			return lock, err
		}
		if _, err = os.Lstat(o.Output); !os.IsNotExist(err) {
			return lock, fmt.Errorf("output must not already exist: %s", o.Output)
		}
		parent = filepath.Dir(o.Output)
	}
	work, err := os.MkdirTemp(parent, ".adpm-system-")
	if err != nil {
		return lock, err
	}
	defer os.RemoveAll(work)
	work, err = filepath.EvalSymlinks(work)
	if err != nil {
		return lock, err
	}
	root := filepath.Join(work, "root")
	if err = os.Mkdir(root, 0755); err != nil {
		return lock, err
	}
	overlay := filepath.Join(work, "overlay")
	if err = os.Mkdir(overlay, 0755); err != nil {
		return lock, err
	}
	for _, source := range m.Overlays {
		if err = copyOverlay(source, overlay); err != nil {
			return lock, err
		}
	}
	for _, f := range m.Files {
		mode := os.FileMode(f.Mode)
		if mode == 0 {
			mode = 0644
		}
		path := filepath.Join(overlay, f.Path)
		if err = writeNew(path, []byte(f.Content), mode); err != nil {
			return lock, err
		}
	}
	if err = filepath.WalkDir(overlay, func(path string, e os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == overlay {
			return nil
		}
		rel, _ := filepath.Rel(overlay, path)
		info, err := e.Info()
		if err != nil {
			return err
		}
		h := sha256.New()
		fmt.Fprintf(h, "%o\x00", info.Mode())
		if !e.IsDir() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = io.Copy(h, f)
			f.Close()
			if err != nil {
				return err
			}
		}
		lock.Overlays[filepath.ToSlash(rel)] = hex.EncodeToString(h.Sum(nil))
		return nil
	}); err != nil {
		return lock, err
	}
	var pinned *Lock
	if o.Locked != "" {
		data, err := os.ReadFile(o.Locked)
		if err != nil {
			return lock, err
		}
		var old Lock
		if err = json.Unmarshal(data, &old); err != nil {
			return lock, err
		}
		a, _ := json.Marshal(lock.Template)
		b, _ := json.Marshal(old.Template)
		x, _ := json.Marshal(lock.Overlays)
		y, _ := json.Marshal(old.Overlays)
		if old.Schema != 1 || !bytes.Equal(a, b) || !bytes.Equal(x, y) {
			return lock, fmt.Errorf("system lock differs from template or overlay inputs")
		}
		pinned = &old
	}
	opts := o.Install
	opts.Context = ctx
	opts.Root = root
	opts.TargetPlatform = m.Platform
	requests := m.Packages
	if pinned != nil && len(m.Packages) > 0 {
		requests = append([]string(nil), m.Packages...)
		for _, p := range pinned.Packages {
			requests = append(requests, p.Name+"="+p.Version)
		}
		opts.ExpectedPlan = append([]resolve.Package{}, pinned.Packages...)
	}
	if len(requests) > 0 {
		var plan bytes.Buffer
		opts.Stdout = &plan
		if err = opts.ResolveInstall(requests, m.Repositories, true); err != nil {
			return lock, err
		}
		if err = json.Unmarshal(plan.Bytes(), &lock.Packages); err != nil {
			return lock, err
		}
	}
	if pinned != nil {
		a, _ := json.Marshal(lock.Packages)
		b, _ := json.Marshal(pinned.Packages)
		if !bytes.Equal(a, b) {
			return lock, fmt.Errorf("system lock package set differs")
		}
	}
	if o.PlanOnly {
		return lock, nil
	}
	if err = ctx.Err(); err != nil {
		return lock, err
	}
	if len(requests) > 0 {
		opts.Stdout = o.Install.Stdout
		opts.ExpectedPlan = lock.Packages
		if err = opts.ResolveInstall(requests, m.Repositories, false); err != nil {
			return lock, err
		}
	}
	if err = copyOverlay(overlay, root); err != nil {
		return lock, err
	}
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return lock, err
	}
	if err = writeNew(filepath.Join(root, "var/lib/adpm/system-lock.json"), append(data, '\n'), 0600); err != nil {
		return lock, err
	}
	if err = ctx.Err(); err != nil {
		return lock, err
	}
	if _, err = os.Lstat(o.Output); !os.IsNotExist(err) {
		return lock, fmt.Errorf("output appeared during build: %s", o.Output)
	}
	if err = os.Rename(root, o.Output); err != nil {
		return lock, err
	}
	return lock, nil
}

func safePath(path string) error {
	p := filepath.ToSlash(path)
	if p == "" || p == "." || filepath.IsAbs(path) || filepath.Clean(path) != path || p == ".." || strings.HasPrefix(p, "../") || strings.ContainsRune(p, 0) {
		return fmt.Errorf("unsafe system path %q", path)
	}
	if p == "var/lib/adpm" || strings.HasPrefix(p, "var/lib/adpm/") {
		return fmt.Errorf("system overlay cannot write ADPM state")
	}
	return nil
}
func safeMode(mode os.FileMode) error {
	if mode.Perm()&0022 != 0 || mode & ^os.FileMode(0777|os.ModeDir) != 0 {
		return fmt.Errorf("unsafe system file mode %o", mode)
	}
	return nil
}

func copyOverlay(source, target string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("overlay must be a real directory: %s", source)
	}
	return filepath.WalkDir(source, func(path string, e os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == source {
			return nil
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if err = safePath(rel); err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if err = safeMode(info.Mode()); err != nil {
			return err
		}
		dst := filepath.Join(target, rel)
		if e.IsDir() {
			return directory(dst, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("overlay requires regular files and directories: %s", path)
		}
		if err = directory(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return fmt.Errorf("overlay collision at %s: %w", rel, err)
		}
		_, err = io.Copy(out, in)
		closeErr := out.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
}

// directory refuses symlink parents, including paths created by package payloads/hooks.
func directory(path string, mode os.FileMode) error {
	if parent := filepath.Dir(path); parent != path {
		if err := directory(parent, 0755); err != nil {
			return err
		}
	}
	info, err := os.Lstat(path)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("not a real directory: %s", path)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	return os.Mkdir(path, mode)
}
func writeNew(path string, data []byte, mode os.FileMode) error {
	if err := directory(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
