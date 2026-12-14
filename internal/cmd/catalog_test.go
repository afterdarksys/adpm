package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguredCatalogCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ADPM_DB", filepath.Join(dir, "db"))
	index := filepath.Join(dir, "index.json")
	if err := os.WriteFile(index, []byte(`{"packages":[{"name":"Demo","version":"1"},{"name":"other","version":"2"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := effectiveConfig
	t.Cleanup(func() { effectiveConfig = old })
	effectiveConfig = map[string]interface{}{"repositories": []interface{}{map[string]interface{}{"name": "local", "path": index}}}
	refresh := newCatalogCommand("refresh", "", false, true)
	refresh.SetOut(&bytes.Buffer{})
	if err := refresh.Execute(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	search := newCatalogCommand("search QUERY", "", true, false)
	var out bytes.Buffer
	search.SetOut(&out)
	search.SetArgs([]string{"dEm", "--offline", "--json", "--repo", "@local"})
	if err := search.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Demo") || strings.Contains(out.String(), "other") {
		t.Fatal(out.String())
	}
	list := newCatalogCommand("list", "", false, false)
	list.SetArgs([]string{"--repo", "missing"})
	if err := list.Execute(); err == nil {
		t.Fatal("unknown repository accepted")
	}
}
