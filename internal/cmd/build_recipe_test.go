package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBuildRecipeCLI(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	recipe := filepath.Join(dir, "package.yaml")
	text := `schema: 1
name: recipe-cli
version: "1"
source:
  path: source
steps:
  build: 'echo compiled > artifact'
  check: 'test -s artifact'
  install: 'cp artifact "$DESTDIR/artifact"'
`
	if err := os.WriteFile(recipe, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "output")
	command := exec.Command(os.Args[0], "-test.run=^TestLoggingCLIHelper$", "--", "build", "--recipe", recipe, "--output", output, "--compress", "gzip", "--no-record-build")
	command.Env = append(os.Environ(), "ADPM_LOG_TEST_HELPER=1", "HOME="+dir, "ADPM_CONFIG=", "ADPM_AUTO_CONFIG=", "ADPM_LOG_FILE=")
	data, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	if _, err := os.Stat(filepath.Join(output, "recipe-cli-1.adpm")); err != nil {
		t.Fatal(err)
	}
}
