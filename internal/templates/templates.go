// Package templates resolves declarative package and system definitions without executing code.
package templates

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed builtin/*.yaml
var builtins embed.FS

type Parameter struct {
	Default  *string  `yaml:"default,omitempty"`
	Required bool     `yaml:"required,omitempty"`
	Enum     []string `yaml:"enum,omitempty"`
}

type Definition struct {
	Schema     int                  `yaml:"schema"`
	Kind       string               `yaml:"kind"`
	Extends    string               `yaml:"extends,omitempty"`
	Parameters map[string]Parameter `yaml:"parameters,omitempty"`
	Values     map[string]string    `yaml:"values,omitempty"`
	Recipe     map[string]any       `yaml:"recipe,omitempty"`
	System     map[string]any       `yaml:"system,omitempty"`
}

type Resolved struct {
	Schema   int               `json:"schema"`
	Kind     string            `json:"kind"`
	Inputs   map[string]string `json:"inputs"`
	Document map[string]any    `json:"document"`
}

var variable = regexp.MustCompile(`\$\{\{\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*\}\}`)
var parameterName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func Names() []string {
	entries, _ := builtins.ReadDir("builtin")
	var names []string
	for _, e := range entries {
		names = append(names, "builtin:"+strings.TrimSuffix(e.Name(), ".yaml"))
	}
	sort.Strings(names)
	return names
}

func Decode(data []byte, value any) error {
	if len(data) > 1<<20 {
		return fmt.Errorf("definition exceeds 1 MiB")
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(value); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("expected exactly one YAML document")
	}
	return nil
}

func Resolve(path string, values map[string]string) (Resolved, error) {
	r := Resolved{Schema: 1, Inputs: map[string]string{}}
	d, err := load(path, map[string]bool{}, r.Inputs, 0)
	if err != nil {
		return r, err
	}
	r.Kind = d.Kind
	for k, v := range values {
		if d.Values == nil {
			d.Values = map[string]string{}
		}
		d.Values[k] = v
	}
	vars := map[string]string{}
	for k := range d.Values {
		if _, ok := d.Parameters[k]; !ok {
			return r, fmt.Errorf("unknown parameter %q", k)
		}
	}
	for k, p := range d.Parameters {
		if !parameterName.MatchString(k) {
			return r, fmt.Errorf("invalid parameter %q", k)
		}
		v, ok := d.Values[k]
		if !ok && p.Default != nil {
			v, ok = *p.Default, true
		}
		if (!ok || v == "") && p.Required {
			return r, fmt.Errorf("missing required parameter %q", k)
		}
		if len(p.Enum) > 0 {
			found := false
			for _, choice := range p.Enum {
				if v == choice {
					found = true
				}
			}
			if !found {
				return r, fmt.Errorf("parameter %s must be one of %v", k, p.Enum)
			}
		}
		vars[k] = v
	}
	doc := d.Recipe
	if d.Kind == "system" {
		doc = d.System
	}
	rendered, err := render(doc, vars)
	if err != nil {
		return r, err
	}
	r.Document = rendered.(map[string]any)
	// All relative input paths are rooted at the leaf definition, including inherited paths.
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return r, err
	}
	if strings.HasPrefix(path, "builtin:") {
		base, err = os.Getwd()
		if err != nil {
			return r, err
		}
	}
	if r.Kind == "package" {
		if source, ok := r.Document["source"].(map[string]any); ok {
			if p, ok := source["path"].(string); ok && p != "" {
				source["path"] = absolute(base, p)
			}
		}
	} else {
		for _, key := range []string{"repositories", "overlays"} {
			if list, ok := r.Document[key].([]any); ok {
				for i, item := range list {
					if p, ok := item.(string); ok && !strings.HasPrefix(p, "https://") && !strings.HasPrefix(p, "@") {
						list[i] = absolute(base, p)
					}
				}
			}
		}
	}
	return r, nil
}

func absolute(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

func load(path string, seen map[string]bool, inputs map[string]string, depth int) (Definition, error) {
	var d Definition
	if depth >= 16 {
		return d, fmt.Errorf("template inheritance exceeds 16 levels")
	}
	var data []byte
	var err error
	if strings.HasPrefix(path, "builtin:") {
		name := strings.TrimPrefix(path, "builtin:")
		if strings.ContainsAny(name, "/\\.") {
			return d, fmt.Errorf("invalid builtin name")
		}
		data, err = builtins.ReadFile("builtin/" + name + ".yaml")
	} else {
		path, err = filepath.Abs(path)
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err == nil {
			var f *os.File
			f, err = os.Open(path)
			if err == nil {
				defer f.Close()
				data, err = io.ReadAll(io.LimitReader(f, (1<<20)+1))
			}
		}
	}
	if err != nil {
		return d, err
	}
	if seen[path] {
		return d, fmt.Errorf("template inheritance cycle at %s", path)
	}
	seen[path] = true
	defer delete(seen, path)
	if err = Decode(data, &d); err != nil {
		return d, fmt.Errorf("%s: %w", path, err)
	}
	if d.Schema != 1 || (d.Kind != "package" && d.Kind != "system") {
		return d, fmt.Errorf("template requires schema: 1 and kind: package or system")
	}
	if (d.Kind == "package" && d.System != nil) || (d.Kind == "system" && d.Recipe != nil) {
		return d, fmt.Errorf("template kind and body disagree")
	}
	inputs[path] = fmt.Sprintf("%x", sha256.Sum256(data))
	if d.Extends != "" {
		parent := d.Extends
		if !strings.HasPrefix(parent, "builtin:") {
			if strings.HasPrefix(path, "builtin:") {
				return d, fmt.Errorf("builtin cannot extend local file")
			}
			parent = absolute(filepath.Dir(path), parent)
		}
		p, e := load(parent, seen, inputs, depth+1)
		if e != nil {
			return d, e
		}
		if p.Kind != d.Kind {
			return d, fmt.Errorf("cannot inherit a different template kind")
		}
		p.Recipe = merge(p.Recipe, d.Recipe)
		p.System = merge(p.System, d.System)
		if p.Parameters == nil {
			p.Parameters = map[string]Parameter{}
		}
		for k, v := range d.Parameters {
			p.Parameters[k] = v
		}
		if p.Values == nil {
			p.Values = map[string]string{}
		}
		for k, v := range d.Values {
			p.Values[k] = v
		}
		d = p
	}
	if d.Recipe == nil && d.Kind == "package" {
		d.Recipe = map[string]any{}
	}
	if d.System == nil && d.Kind == "system" {
		d.System = map[string]any{}
	}
	return d, nil
}

func merge(base, override map[string]any) map[string]any {
	if base == nil {
		base = map[string]any{}
	}
	for k, v := range override {
		if m, ok := v.(map[string]any); ok {
			old, _ := base[k].(map[string]any)
			base[k] = merge(old, m)
		} else {
			base[k] = v
		}
	}
	return base
}

func render(value any, vars map[string]string) (any, error) {
	switch v := value.(type) {
	case string:
		var err error
		s := variable.ReplaceAllStringFunc(v, func(match string) string {
			key := variable.FindStringSubmatch(match)[1]
			x, ok := vars[key]
			if !ok {
				err = fmt.Errorf("undeclared parameter %q", key)
			}
			return x
		})
		return s, err
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			if strings.Contains(k, "${{") {
				return nil, fmt.Errorf("parameters in mapping keys are unsupported")
			}
			y, e := render(x, vars)
			if e != nil {
				return nil, e
			}
			out[k] = y
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			y, e := render(x, vars)
			if e != nil {
				return nil, e
			}
			out[i] = y
		}
		return out, nil
	default:
		return v, nil
	}
}

// CheckLock fails when either the template files or the resolved definition changed.
func (r Resolved) CheckLock(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var old Resolved
	if err = json.Unmarshal(data, &old); err != nil {
		return err
	}
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(old)
	if !bytes.Equal(a, b) {
		return fmt.Errorf("template lock differs from resolved inputs")
	}
	return nil
}
