// Package resolve selects one version per package, including installed packages,
// from a finite candidate set. It never performs filesystem or network changes.
package resolve

import (
	"fmt"
	"sort"
	"strings"

	"github.com/afterdarksys/adpm/internal/state"
)

type Requirement struct {
	PackageOnly bool   `json:"package_only,omitempty"`
	Name        string `json:"name"`
	Constraint  string `json:"constraint"`
	From        string `json:"from,omitempty"`
}
type Package struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Dependencies []Requirement     `json:"dependencies,omitempty"`
	Provides     map[string]string `json:"provides,omitempty"`
	Replaces     []Requirement     `json:"replaces,omitempty"`
	Conflicts    []Requirement     `json:"conflicts,omitempty"`
	Installed    bool              `json:"installed,omitempty"`
	Archive      string            `json:"archive,omitempty"`
	SHA256       string            `json:"sha256,omitempty"`
}

func Requirements(meta map[string]any, field string) ([]Requirement, error) {
	value := meta[field]
	if value == nil {
		return nil, nil
	}
	raw, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an object", field)
	}
	var out []Requirement
	for name, value := range raw {
		if _, err := state.EnsureIdentity(name, "dependency"); err != nil {
			return nil, err
		}
		constraint := "*"
		switch v := value.(type) {
		case string:
			constraint = v
		case map[string]any:
			typ, _ := v["type"].(string)
			if typ == "python" {
				continue
			}
			if typ != "" && typ != "adpm" {
				return nil, fmt.Errorf("unsupported dependency type %q", typ)
			}
			if v["version"] != nil {
				var ok bool
				constraint, ok = v["version"].(string)
				if !ok {
					return nil, fmt.Errorf("%s version must be a string", name)
				}
			}
		default:
			return nil, fmt.Errorf("invalid dependency declaration for %s", name)
		}
		if _, err := Match("0", constraint); err != nil {
			return nil, err
		}
		out = append(out, Requirement{Name: name, Constraint: constraint})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func FromMetadata(meta map[string]any) (Package, error) {
	p := Package{}
	p.Name, _ = meta["name"].(string)
	p.Version, _ = meta["version"].(string)
	if _, err := state.EnsureIdentity(p.Name, "package"); err != nil {
		return p, err
	}
	if !ValidVersion(p.Version) {
		return p, fmt.Errorf("%s: invalid version %q", p.Name, p.Version)
	}
	var err error
	p.Dependencies, err = Requirements(meta, "dependencies")
	if err != nil {
		return p, err
	}
	p.Replaces, err = Requirements(meta, "replaces")
	if err != nil {
		return p, err
	}
	for _, r := range p.Replaces {
		if r.Name == p.Name {
			return p, fmt.Errorf("package cannot replace itself")
		}
	}
	p.Conflicts, err = Requirements(meta, "conflicts")
	if err != nil {
		return p, err
	}
	if value := meta["provides"]; value != nil {
		raw, ok := value.(map[string]any)
		if !ok {
			return p, fmt.Errorf("provides must map capabilities to versions")
		}
		p.Provides = map[string]string{}
		for name, v := range raw {
			if _, err := state.EnsureIdentity(name, "capability"); err != nil {
				return p, err
			}
			version, ok := v.(string)
			if !ok || !ValidVersion(version) {
				return p, fmt.Errorf("invalid provided version for %s", name)
			}
			if name == p.Name {
				return p, fmt.Errorf("provides cannot override package identity %s", name)
			}
			p.Provides[name] = version
		}
	}
	for i := range p.Dependencies {
		p.Dependencies[i].From = p.Name + "@" + p.Version
	}
	return p, nil
}
func Satisfies(p Package, r Requirement) bool {
	if r.PackageOnly && p.Name != r.Name {
		return false
	}
	v, ok := p.Provides[r.Name]
	if p.Name == r.Name {
		v, ok = p.Version, true
	}
	if !ok {
		return false
	}
	match, err := Match(v, r.Constraint)
	return err == nil && match
}

// Replaces applies to actual package identity, never virtual capabilities.
func Replaces(a, b Package) bool {
	for _, r := range a.Replaces {
		r.PackageOnly = true
		if Satisfies(b, r) {
			return true
		}
	}
	return false
}
func conflict(a, b Package) bool {
	if Replaces(a, b) || Replaces(b, a) {
		return true
	}

	for _, r := range a.Conflicts {
		if Satisfies(b, r) {
			return true
		}
	}
	for _, r := range b.Conflicts {
		if Satisfies(a, r) {
			return true
		}
	}
	return false
}

// Solve preserves installed names unless a selected package explicitly replaces
// their installed version. Installed releases are preferred
// unless explicitly requested. Backtracking handles diamonds and provider choices.
func Solve(candidates []Package, requested []Requirement) ([]Package, error) {
	roots := append([]Requirement{}, requested...)
	explicit := map[string]bool{}
	for _, r := range requested {
		explicit[r.Name] = true
	}
	installed := map[string]bool{}
	for _, p := range candidates {
		if p.Installed {
			installed[p.Name] = true
		}
	}
	var names []string
	for name := range installed {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		roots = append(roots, Requirement{Name: name, Constraint: "*", From: "installed system", PackageOnly: true})
	}
	pool := append([]Package{}, candidates...)
	sort.SliceStable(pool, func(i, j int) bool {
		a, b := pool[i], pool[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if !explicit[a.Name] && a.Installed != b.Installed {
			return a.Installed
		}
		if c := Compare(a.Version, b.Version); c != 0 {
			return c > 0
		}
		if a.Installed != b.Installed {
			return a.Installed
		}
		return a.Archive < b.Archive
	})
	steps := 0
	var search func([]Requirement, map[string]Package) (map[string]Package, error)
	search = func(pending []Requirement, selected map[string]Package) (map[string]Package, error) {
		steps++
		if steps > 100000 {
			return nil, fmt.Errorf("dependency resolution exceeded search limit")
		}
		if len(pending) == 0 {
			if _, err := order(selected); err != nil {
				return nil, err
			}
			return selected, nil
		}
		r := pending[0]
		if r.PackageOnly && r.From == "installed system" {
			for _, original := range pool {
				if original.Installed && original.Name == r.Name {
					for _, replacement := range selected {
						if Replaces(replacement, original) {
							return search(pending[1:], selected)
						}
					}
				}
			}
		}
		if _, err := Match("0", r.Constraint); err != nil {
			return nil, err
		}
		for _, p := range selected {
			if Satisfies(p, r) {
				return search(pending[1:], selected)
			}
		}
		var last error
		for _, p := range pool {
			if !Satisfies(p, r) {
				continue
			}
			if _, exists := selected[p.Name]; exists {
				continue
			}
			compatible := true
			for _, other := range selected {
				if conflict(p, other) {
					compatible = false
					break
				}
			}
			if !compatible {
				continue
			}
			next := map[string]Package{}
			for k, v := range selected {
				next[k] = v
			}
			next[p.Name] = p
			todo := append(append([]Requirement{}, p.Dependencies...), pending[1:]...)
			result, err := search(todo, next)
			if err == nil {
				return result, nil
			}
			last = err
		}
		msg := fmt.Sprintf("%s requires %s %s: no compatible package selection", r.From, r.Name, r.Constraint)
		if r.From == "" {
			msg = strings.TrimPrefix(msg, " requires ")
		}
		if last != nil {
			return nil, fmt.Errorf("%s; %w", msg, last)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	selected, err := search(roots, map[string]Package{})
	if err != nil {
		return nil, err
	}
	return order(selected)
}

func order(selected map[string]Package) ([]Package, error) {
	// Deterministic dependency-first traversal; runtime cycles close a back edge.
	// Installers must unpack the entire selected set before configuring packages.
	var result []Package
	marks := map[string]int{}
	var visit func(string) error
	visit = func(name string) error {
		if marks[name] == 2 {
			return nil
		}
		if marks[name] == 1 {
			return nil // Runtime cycles are unpacked together before configuration.
		}
		marks[name] = 1
		p := selected[name]
		for _, r := range p.Dependencies {
			var providers []string
			for n, q := range selected {
				if Satisfies(q, r) {
					providers = append(providers, n)
				}
			}
			sort.Strings(providers)
			if len(providers) > 0 && providers[0] != name {
				if err := visit(providers[0]); err != nil {
					return err
				}
			}
		}
		marks[name] = 2
		result = append(result, p)
		return nil
	}
	var names []string
	for name := range selected {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Validate checks a concrete final system, without selecting replacements.
func Validate(packages []Package) error {
	for i, p := range packages {
		for _, r := range p.Dependencies {
			found := false
			for _, q := range packages {
				if Satisfies(q, r) {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%s requires %s %s (missing dependency or version conflict)", p.Name, r.Name, r.Constraint)
			}
		}
		for _, q := range packages[i+1:] {
			if conflict(p, q) {
				return fmt.Errorf("package conflict: %s and %s", p.Name, q.Name)
			}
		}
	}
	return nil
}
