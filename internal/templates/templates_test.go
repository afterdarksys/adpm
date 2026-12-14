package templates

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestInheritanceAndParameters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.yaml")
	put(t, path, `schema: 1
kind: package
extends: builtin:go
values: {name: hello, version: "1"}
recipe:
  steps:
    check: 'echo custom'
`)
	r, err := Resolve(path, map[string]string{"name": "world"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Document["name"] != "world" {
		t.Fatal(r)
	}
	steps := r.Document["steps"].(map[string]any)
	if steps["check"] != "echo custom" || !strings.Contains(steps["build"].(string), "go build") {
		t.Fatal(steps)
	}
	if r.Document["source"].(map[string]any)["path"] != dir {
		t.Fatal(r.Document)
	}
	data, _ := json.Marshal(r)
	lock := filepath.Join(dir, "lock.json")
	put(t, lock, string(data))
	if err = r.CheckLock(lock); err != nil {
		t.Fatal(err)
	}
	r.Document["version"] = "2"
	if r.CheckLock(lock) == nil {
		t.Fatal("accepted changed lock")
	}
}
func TestRejectedDefinitions(t *testing.T) {
	for _, body := range []string{
		"schema: 1\nkind: package\nextends: self.yaml\n",
		"schema: 1\nkind: package\nextends: builtin:base-system\n",
		"schema: 1\nkind: package\nunknown: true\n",
		"schema: 1\nkind: package\nrecipe: {name: '${{ missing }}'}\n",
		"schema: 1\nkind: package\nextends: builtin:go\n",
		"schema: 1\nkind: package\nparameters: {x: {enum: [a, b]}}\nvalues: {x: c}\n",
		"schema: 1\nkind: package\nvalues: {unknown: x}\n",
		"schema: 1\nkind: package\n---\nschema: 1\n",
	} {
		t.Run(body, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "self.yaml")
			put(t, path, body)
			if _, err := Resolve(path, nil); err == nil {
				t.Fatal("accepted invalid template")
			}
		})
	}
}
func TestValuesStayScalar(t *testing.T) {
	r, err := Resolve("builtin:go", map[string]string{"name": "hello\nsteps:\n  build: evil", "version": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Document["name"] != "hello\nsteps:\n  build: evil" {
		t.Fatal(r.Document)
	}
	if !strings.HasPrefix(r.Document["steps"].(map[string]any)["build"].(string), "go build") {
		t.Fatal("value injected YAML")
	}
}
func TestAllBuiltins(t *testing.T) {
	for _, name := range Names() {
		values := map[string]string{"name": "hello", "version": "1"}
		if name == "builtin:base-system" {
			values = map[string]string{"name": "base", "platform": "linux-x86_64"}
		}
		if _, err := Resolve(name, values); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
